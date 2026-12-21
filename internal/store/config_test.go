package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func env(kv ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

const fullConfig = `schema_version: 1
listen: "127.0.0.1:9000"
allowed_origin: "https://gitomat.tailnet.ts.net"
defaults:
  runner: claude
  model: some-model
  step_timeout: 45m
  kill_grace: 5s
limits:
  max_concurrent_steps: 1
projects:
  demo:
    repo_path: ~/repos/demo
    branch: main
    default_workflow: feature
    protected_paths:
      - VISION.md
      - ./docs/
`

func TestDecodeFullConfig(t *testing.T) {
	c, err := DecodeConfig([]byte(fullConfig))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(env()); err != nil {
		t.Fatal(err)
	}
	s, err := c.Settings(env())
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{
		Listen: "127.0.0.1:9000", AllowedOrigin: "https://gitomat.tailnet.ts.net",
		Runner: "claude", Model: "some-model", StepTimeout: 45 * time.Minute,
		KillGrace: 5 * time.Second, MaxConcurrentSteps: 1,
	}
	if s != want {
		t.Fatalf("settings = %+v, want %+v", s, want)
	}
	p := c.Projects["demo"]
	if p.Workflow() != "feature" || p.RepoPath != "~/repos/demo" || len(p.ProtectedPaths) != 2 {
		t.Fatalf("project = %+v", p)
	}
}

func TestMinimalConfigDefaults(t *testing.T) {
	c, err := DecodeConfig([]byte("schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(env()); err != nil {
		t.Fatal(err)
	}
	s, _ := c.Settings(env())
	want := Settings{Listen: DefaultListen, Runner: "codex", StepTimeout: 15 * time.Minute,
		KillGrace: 10 * time.Second, MaxConcurrentSteps: 2}
	if s != want {
		t.Fatalf("settings = %+v, want %+v", s, want)
	}
	if got := c.Projects["demo"].Workflow(); got != "default" {
		t.Fatalf("omitted default_workflow = %q, want default", got)
	}
}

func TestDecodeRejects(t *testing.T) {
	cases := map[string]string{
		"unknown top-level key": "schema_version: 1\nlisten_addr: x\n",
		"unknown nested key":    "schema_version: 1\ndefaults:\n  runer: codex\n",
		"unknown project key":   "schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n    publish: push\n",
		"wrong type":            "schema_version: one\n",
		"bad duration":          "schema_version: 1\ndefaults:\n  step_timeout: soon\n",
		"zero duration":         "schema_version: 1\ndefaults:\n  kill_grace: 0s\n",
		"negative duration":     "schema_version: 1\ndefaults:\n  step_timeout: -1m\n",
		"empty":                 "",
		"two documents":         "schema_version: 1\n---\nschema_version: 1\n",
		"float schema version":  "schema_version: 1.5\n",
		"float schema 1.0":      "schema_version: 1.0\n",
		"quoted schema version": "schema_version: \"1\"\n",
		"float max concurrent":  "schema_version: 1\nlimits:\n  max_concurrent_steps: 2.9\n",
		"null max concurrent":   "schema_version: 1\nlimits:\n  max_concurrent_steps: ~\n",
		"empty workflow":        "schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n    default_workflow: \"\"\n",
		"null workflow":         "schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n    default_workflow:\n",
	}
	for name, doc := range cases {
		if _, err := DecodeConfig([]byte(doc)); err == nil {
			t.Errorf("%s: expected decode error", name)
		} else {
			var ce *ConfigError
			if !errors.As(err, &ce) {
				t.Errorf("%s: error %v is not a ConfigError", name, err)
			}
		}
	}
}

func TestDecodeRejectsNonIntegerAndEmptyWorkflow(t *testing.T) {
	cases := map[string]struct{ doc, want string }{
		"schema_version 1.5": {"schema_version: 1.5\n", "schema_version must be an integer"},
		"max_concurrent 2.9": {"schema_version: 1\nlimits:\n  max_concurrent_steps: 2.9\n", "limits.max_concurrent_steps must be an integer"},
		"empty workflow":     {"schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n    default_workflow: \"\"\n", "projects.demo.default_workflow must be a non-empty"},
		"null workflow":      {"schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n    default_workflow:\n", "projects.demo.default_workflow must be a non-empty"},
	}
	for name, tc := range cases {
		_, err := DecodeConfig([]byte(tc.doc))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got error %v, want it to contain %q", name, err, tc.want)
		}
	}

	c, err := DecodeConfig([]byte("schema_version: 1\nlimits:\n  max_concurrent_steps: 3\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(env()); err != nil {
		t.Fatal(err)
	}
	if *c.Limits.MaxConcurrentSteps != 3 || c.Projects["demo"].Workflow() != DefaultWorkflowName {
		t.Fatalf("unexpected config %+v", c)
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]string{
		"schema version":       "schema_version: 2\n",
		"missing schema":       "listen: 127.0.0.1:1\n",
		"runner":               "schema_version: 1\ndefaults:\n  runner: gpt\n",
		"limits":               "schema_version: 1\nlimits:\n  max_concurrent_steps: 0\n",
		"non-loopback listen":  "schema_version: 1\nlisten: 0.0.0.0:8787\n",
		"all-interfaces":       "schema_version: 1\nlisten: \":8787\"\n",
		"hostname listen":      "schema_version: 1\nlisten: example.com:8787\n",
		"bad port":             "schema_version: 1\nlisten: 127.0.0.1:http\n",
		"origin path":          "schema_version: 1\nallowed_origin: https://x.ts.net/app\n",
		"origin slash":         "schema_version: 1\nallowed_origin: https://x.ts.net/\n",
		"origin query":         "schema_version: 1\nallowed_origin: https://x.ts.net?a=1\n",
		"origin fragment":      "schema_version: 1\nallowed_origin: \"https://x.ts.net#f\"\n",
		"origin scheme":        "schema_version: 1\nallowed_origin: ftp://x.ts.net\n",
		"origin userinfo":      "schema_version: 1\nallowed_origin: https://u@x.ts.net\n",
		"origin port too big":  "schema_version: 1\nallowed_origin: https://example.com:99999\n",
		"origin port zero":     "schema_version: 1\nallowed_origin: https://example.com:0\n",
		"origin port empty":    "schema_version: 1\nallowed_origin: \"https://example.com:\"\n",
		"origin port padded":   "schema_version: 1\nallowed_origin: https://example.com:08443\n",
		"origin port alpha":    "schema_version: 1\nallowed_origin: https://example.com:https\n",
		"project name":         "schema_version: 1\nprojects:\n  Demo:\n    repo_path: /r\n    branch: main\n",
		"missing repo":         "schema_version: 1\nprojects:\n  demo:\n    branch: main\n",
		"bad branch":           "schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: a..b\n",
		"missing branch":       "schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n",
		"bad workflow":         "schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n    default_workflow: Bad_Name\n",
		"absolute protected":   "schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n    protected_paths: [/etc]\n",
		"dotdot protected":     "schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n    protected_paths: [a/../b]\n",
		"empty protected path": "schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n    protected_paths: [\"./\"]\n",
	}
	for name, doc := range cases {
		c, err := DecodeConfig([]byte(doc))
		if err != nil {
			t.Errorf("%s: unexpected decode error %v", name, err)
			continue
		}
		if err := c.Validate(env()); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}

func TestListenAndOriginAccept(t *testing.T) {
	for _, a := range []string{"127.0.0.1:8787", "127.0.0.2:1", "[::1]:8787", "localhost:8787"} {
		if err := ValidateListen(a); err != nil {
			t.Errorf("ValidateListen(%q) = %v", a, err)
		}
	}
	for _, o := range []string{"https://gitomat.tailnet.ts.net", "http://127.0.0.1:8787", "https://[::1]:8443", "https://example.com:65535", "http://localhost:1"} {
		if err := ValidateOrigin(o); err != nil {
			t.Errorf("ValidateOrigin(%q) = %v", o, err)
		}
	}
}

func TestEnvironmentOverrides(t *testing.T) {
	c, err := DecodeConfig([]byte("schema_version: 1\nlisten: 0.0.0.0:8787\nallowed_origin: https://file.example\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(env()); err == nil {
		t.Fatal("non-loopback listen without override should fail")
	}
	getenv := env("GM_LISTEN", "127.0.0.1:9999", "GM_ALLOWED_ORIGIN", "https://env.example")
	if err := c.Validate(getenv); err != nil {
		t.Fatalf("GM_LISTEN override should make config valid: %v", err)
	}
	s, _ := c.Settings(getenv)
	if s.Listen != "127.0.0.1:9999" || s.AllowedOrigin != "https://env.example" {
		t.Fatalf("overrides not applied: %+v", s)
	}

	ok, _ := DecodeConfig([]byte("schema_version: 1\n"))
	if err := ok.Validate(env("GM_LISTEN", "10.0.0.1:80")); err == nil {
		t.Fatal("non-loopback GM_LISTEN should fail")
	}
	if err := ok.Validate(env("GM_ALLOWED_ORIGIN", "https://x/path")); err == nil {
		t.Fatal("invalid GM_ALLOWED_ORIGIN should fail")
	}
}

func TestEncodeRoundTripIsMinimal(t *testing.T) {
	c := &Config{SchemaVersion: 1, Projects: map[string]Project{"demo": {RepoPath: "/r", Branch: "main"}}}
	data, err := EncodeConfig(c)
	if err != nil {
		t.Fatal(err)
	}
	want := "schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n"
	if string(data) != want {
		t.Fatalf("encoded:\n%s\nwant:\n%s", data, want)
	}

	full, _ := DecodeConfig([]byte(fullConfig))
	data, err = EncodeConfig(full)
	if err != nil {
		t.Fatal(err)
	}
	again, err := DecodeConfig(data)
	if err != nil {
		t.Fatalf("re-decode: %v\n%s", err, data)
	}
	if again.Defaults != full.Defaults || *again.Limits.MaxConcurrentSteps != 1 || again.Projects["demo"].DefaultWorkflow != "feature" {
		t.Fatalf("round trip lost data:\n%s", data)
	}
}

func TestLoadConfigMissing(t *testing.T) {
	s := New(t.TempDir(), env())
	if _, err := s.LoadConfig(); !errors.Is(err, ErrNoConfig) {
		t.Fatalf("err = %v, want ErrNoConfig", err)
	}
}

func TestUpdateConfigAtomicWrite(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "state"), env())
	err := s.UpdateConfig(func(c *Config) error {
		c.Projects = map[string]Project{"demo": {RepoPath: "/r", Branch: "main"}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.SchemaVersion != 1 || c.Projects["demo"].Branch != "main" {
		t.Fatalf("config = %+v", c)
	}
	if _, err := os.Stat(s.ConfigLockPath()); err != nil {
		t.Fatalf("config.lock not created: %v", err)
	}
	assertNoTempFiles(t, s.Root)

	before, _ := os.ReadFile(s.ConfigPath())
	boom := errors.New("boom")
	if err := s.UpdateConfig(func(c *Config) error { c.Listen = "1.2.3.4:1"; return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if err := s.UpdateConfig(func(c *Config) error { c.Listen = "1.2.3.4:1"; return nil }); err == nil {
		t.Fatal("invalid update should fail validation")
	}
	after, _ := os.ReadFile(s.ConfigPath())
	if string(before) != string(after) {
		t.Fatal("failed updates must leave config.yaml unchanged")
	}
	assertNoTempFiles(t, s.Root)
}

func TestUpdateConfigSerializesWriters(t *testing.T) {
	s := New(t.TempDir(), env())
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- s.UpdateConfig(func(c *Config) error {
				if c.Projects == nil {
					c.Projects = map[string]Project{}
				}
				c.Projects[fmt.Sprintf("p%02d", i)] = Project{RepoPath: "/r", Branch: "main"}
				return nil
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	c, err := s.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Projects) != n {
		t.Fatalf("got %d projects, want %d: lost updates", len(c.Projects), n)
	}
}

func TestUpdateConfigWaitsForConfigLock(t *testing.T) {
	s := New(t.TempDir(), env())
	l, err := AcquireLock(s.ConfigLockPath())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.UpdateConfig(func(*Config) error { return nil }) }()
	select {
	case err := <-done:
		t.Fatalf("UpdateConfig finished while config.lock was held: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	l.Release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("leftover temp file %s", e.Name())
		}
	}
}
