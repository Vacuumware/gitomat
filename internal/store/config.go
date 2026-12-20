package store

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/vacuumware/gitomat/internal/ids"
)

const (
	DefaultListen             = "127.0.0.1:8787"
	DefaultRunner             = "codex"
	DefaultStepTimeout        = 30 * time.Minute
	DefaultKillGrace          = 10 * time.Second
	DefaultMaxConcurrentSteps = 2
	DefaultWorkflowName       = "default"
)

// ErrNoConfig is returned by LoadConfig when config.yaml does not exist yet.
var ErrNoConfig = errors.New("config.yaml does not exist")

// ConfigError reports an invalid config.yaml.
type ConfigError struct {
	Msg string
}

func (e *ConfigError) Error() string { return "invalid config.yaml: " + e.Msg }

func configErrorf(format string, args ...any) error {
	return &ConfigError{Msg: fmt.Sprintf(format, args...)}
}

// Config mirrors config.yaml as written on disk. Optional fields keep their
// zero value when omitted; Settings applies defaults and environment overrides.
type Config struct {
	SchemaVersion int                `yaml:"schema_version"`
	Listen        string             `yaml:"listen,omitempty"`
	AllowedOrigin string             `yaml:"allowed_origin,omitempty"`
	Defaults      Defaults           `yaml:"defaults,omitempty"`
	Limits        Limits             `yaml:"limits,omitempty"`
	Projects      map[string]Project `yaml:"projects,omitempty"`
}

type Defaults struct {
	Runner      string   `yaml:"runner,omitempty"`
	Model       string   `yaml:"model,omitempty"`
	StepTimeout Duration `yaml:"step_timeout,omitempty"`
	KillGrace   Duration `yaml:"kill_grace,omitempty"`
}

type Limits struct {
	MaxConcurrentSteps *int `yaml:"max_concurrent_steps,omitempty"`
}

type Project struct {
	RepoPath        string   `yaml:"repo_path"`
	Branch          string   `yaml:"branch"`
	DefaultWorkflow string   `yaml:"default_workflow,omitempty"`
	ProtectedPaths  []string `yaml:"protected_paths,omitempty"`
}

// Workflow returns the project's default workflow name, "default" if unset.
func (p Project) Workflow() string {
	if p.DefaultWorkflow == "" {
		return DefaultWorkflowName
	}
	return p.DefaultWorkflow
}

// Duration is a time.Duration encoded in YAML as a Go duration string ("30m").
type Duration time.Duration

func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	var s string
	if err := node.Decode(&s); err != nil {
		return fmt.Errorf("line %d: duration must be a string like \"30m\"", node.Line)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("line %d: %v", node.Line, err)
	}
	if v <= 0 {
		return fmt.Errorf("line %d: duration %q must be greater than zero", node.Line, s)
	}
	*d = Duration(v)
	return nil
}

func (d Duration) MarshalYAML() (any, error) {
	return time.Duration(d).String(), nil
}

func (d Duration) IsZero() bool { return d == 0 }

// Settings are the effective global values after defaults and environment
// overrides are applied.
type Settings struct {
	Listen             string
	AllowedOrigin      string
	Runner             string
	Model              string
	StepTimeout        time.Duration
	KillGrace          time.Duration
	MaxConcurrentSteps int
}

// Settings resolves effective values: GM_LISTEN and GM_ALLOWED_ORIGIN override
// the file, and omitted fields take their defaults. The effective listen and
// allowed_origin values are validated.
func (c *Config) Settings(getenv func(string) string) (Settings, error) {
	s := Settings{
		Listen:             firstNonEmpty(getenv("GM_LISTEN"), c.Listen, DefaultListen),
		AllowedOrigin:      firstNonEmpty(getenv("GM_ALLOWED_ORIGIN"), c.AllowedOrigin),
		Runner:             firstNonEmpty(c.Defaults.Runner, DefaultRunner),
		Model:              c.Defaults.Model,
		StepTimeout:        DefaultStepTimeout,
		KillGrace:          DefaultKillGrace,
		MaxConcurrentSteps: DefaultMaxConcurrentSteps,
	}
	if c.Defaults.StepTimeout != 0 {
		s.StepTimeout = time.Duration(c.Defaults.StepTimeout)
	}
	if c.Defaults.KillGrace != 0 {
		s.KillGrace = time.Duration(c.Defaults.KillGrace)
	}
	if c.Limits.MaxConcurrentSteps != nil {
		s.MaxConcurrentSteps = *c.Limits.MaxConcurrentSteps
	}
	if err := ValidateListen(s.Listen); err != nil {
		return Settings{}, &ConfigError{Msg: "listen: " + err.Error()}
	}
	if s.AllowedOrigin != "" {
		if err := ValidateOrigin(s.AllowedOrigin); err != nil {
			return Settings{}, &ConfigError{Msg: "allowed_origin: " + err.Error()}
		}
	}
	return s, nil
}

// Validate checks the whole config, including the effective listen and
// allowed_origin values after environment overrides.
func (c *Config) Validate(getenv func(string) string) error {
	if c.SchemaVersion != 1 {
		return configErrorf("schema_version must be 1, got %d", c.SchemaVersion)
	}
	switch c.Defaults.Runner {
	case "", "claude", "codex":
	default:
		return configErrorf("defaults.runner must be claude or codex, got %q", c.Defaults.Runner)
	}
	if m := c.Limits.MaxConcurrentSteps; m != nil && *m < 1 {
		return configErrorf("limits.max_concurrent_steps must be at least 1, got %d", *m)
	}
	for name, p := range c.Projects {
		if err := validateProject(name, p); err != nil {
			return err
		}
	}
	_, err := c.Settings(getenv)
	return err
}

func validateProject(name string, p Project) error {
	if !ids.ValidProject(name) {
		return configErrorf("project name %q must match ^[a-z0-9][a-z0-9._-]{0,63}$", name)
	}
	if p.RepoPath == "" {
		return configErrorf("projects.%s.repo_path is required", name)
	}
	if !ids.ValidBranch(p.Branch) {
		return configErrorf("projects.%s.branch %q is not a valid branch name", name, p.Branch)
	}
	if p.DefaultWorkflow != "" && !ids.ValidWorkflow(p.DefaultWorkflow) {
		return configErrorf("projects.%s.default_workflow %q must match ^[a-z0-9][a-z0-9-]{0,63}$", name, p.DefaultWorkflow)
	}
	for _, pp := range p.ProtectedPaths {
		if err := validateProtectedPath(pp); err != nil {
			return configErrorf("projects.%s.protected_paths: %v", name, err)
		}
	}
	return nil
}

func validateProtectedPath(p string) error {
	trimmed := strings.TrimPrefix(p, "./")
	if trimmed == "" || trimmed == "/" {
		return fmt.Errorf("empty path %q", p)
	}
	if path.IsAbs(trimmed) {
		return fmt.Errorf("absolute path %q is not allowed", p)
	}
	for _, part := range strings.Split(strings.TrimSuffix(trimmed, "/"), "/") {
		if part == ".." {
			return fmt.Errorf("path %q must not contain ..", p)
		}
	}
	return nil
}

// ValidateListen requires a host:port whose host is a loopback IP or "localhost".
func ValidateListen(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%q is not a host:port address", addr)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("%q has an invalid port", addr)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%q must be a loopback address", addr)
	}
	return nil
}

// ValidateOrigin requires an http:// or https:// origin with no user info,
// path, query, or fragment.
func ValidateOrigin(origin string) error {
	u, err := url.Parse(origin)
	if err != nil {
		return fmt.Errorf("%q is not a valid URL", origin)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%q must use http:// or https://", origin)
	}
	if u.Host == "" || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return fmt.Errorf("%q must be scheme://host[:port]", origin)
	}
	if u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(origin, "#") {
		return fmt.Errorf("%q must not have a path, query, or fragment", origin)
	}
	if strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("%q has an empty port", origin)
	}
	if port := u.Port(); port != "" && !validOriginPort(port) {
		return fmt.Errorf("%q has an invalid port", origin)
	}
	return nil
}

// validOriginPort accepts 1-65535 written without leading zeros, the form a
// browser sends in the Origin header, so the configured value can be compared
// against that header verbatim.
func validOriginPort(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == port
}

// DecodeConfig strictly decodes config.yaml: unknown keys, wrong types,
// non-integer scalars in integer fields, explicitly empty default_workflow
// values, and multiple YAML documents are rejected. It does not run Validate.
func DecodeConfig(data []byte) (*Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, configErrorf("file is empty")
		}
		return nil, configErrorf("%v", err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, configErrorf("must contain exactly one YAML document")
	}

	strict := yaml.NewDecoder(bytes.NewReader(data))
	strict.KnownFields(true)
	var c Config
	if err := strict.Decode(&c); err != nil {
		return nil, configErrorf("%v", err)
	}
	if err := checkConfigScalars(&doc); err != nil {
		return nil, &ConfigError{Msg: err.Error()}
	}
	return &c, nil
}

// checkConfigScalars enforces what struct decoding cannot see: the YAML
// decoder truncates floats such as 1.5 into int fields, and an explicit
// default_workflow: "" is indistinguishable from an omitted one once decoded.
func checkConfigScalars(doc *yaml.Node) error {
	root := resolveNode(doc)
	if root.Kind == yaml.DocumentNode && len(root.Content) == 1 {
		root = resolveNode(root.Content[0])
	}
	if n := mappingValue(root, "schema_version"); n != nil {
		if err := requireInt("schema_version", n); err != nil {
			return err
		}
	}
	if n := mappingValue(mappingValue(root, "limits"), "max_concurrent_steps"); n != nil {
		if err := requireInt("limits.max_concurrent_steps", n); err != nil {
			return err
		}
	}
	projects := mappingValue(root, "projects")
	if projects == nil || projects.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(projects.Content); i += 2 {
		name := resolveNode(projects.Content[i]).Value
		n := mappingValue(projects.Content[i+1], "default_workflow")
		if n != nil && (n.Kind != yaml.ScalarNode || n.ShortTag() != "!!str" || n.Value == "") {
			return fmt.Errorf("line %d: projects.%s.default_workflow must be a non-empty workflow name when set", n.Line, name)
		}
	}
	return nil
}

func requireInt(field string, n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!int" {
		return fmt.Errorf("line %d: %s must be an integer, got %q", n.Line, field, n.Value)
	}
	return nil
}

// mappingValue returns the alias-resolved value for key in a mapping node, or
// nil if n is not a mapping or the key is absent.
func mappingValue(n *yaml.Node, key string) *yaml.Node {
	n = resolveNode(n)
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if resolveNode(n.Content[i]).Value == key {
			return resolveNode(n.Content[i+1])
		}
	}
	return nil
}

func resolveNode(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// EncodeConfig renders a config as YAML with two-space indentation.
func EncodeConfig(c *Config) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(c); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// LoadConfig reads, decodes, and validates config.yaml. It returns ErrNoConfig
// if the file does not exist. No lock is needed because writes are atomic renames.
func (s *Store) LoadConfig() (*Config, error) {
	data, err := os.ReadFile(s.ConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoConfig
	}
	if err != nil {
		return nil, err
	}
	c, err := DecodeConfig(data)
	if err != nil {
		return nil, err
	}
	if err := c.Validate(s.getenv); err != nil {
		return nil, err
	}
	return c, nil
}

// UpdateConfig applies fn to the current config under config.lock and writes
// the result atomically. A missing config.yaml starts as an empty
// schema_version 1 config. If fn or validation fails, nothing is written.
func (s *Store) UpdateConfig(fn func(*Config) error) error {
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return err
	}
	l, err := AcquireLock(s.ConfigLockPath())
	if err != nil {
		return err
	}
	defer l.Release()

	c, err := s.LoadConfig()
	if errors.Is(err, ErrNoConfig) {
		c, err = &Config{SchemaVersion: 1}, nil
	}
	if err != nil {
		return err
	}
	if err := fn(c); err != nil {
		return err
	}
	if err := c.Validate(s.getenv); err != nil {
		return err
	}
	data, err := EncodeConfig(c)
	if err != nil {
		return err
	}
	return WriteFileAtomic(s.ConfigPath(), data, 0o644)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
