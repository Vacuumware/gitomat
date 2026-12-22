package contrib_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// writeShim writes an executable sh script named name into dir.
func writeShim(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestNotifyWebhookSignsWithoutSecretInArgv(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	argvLog := filepath.Join(tmp, "argv.log")
	posted := filepath.Join(tmp, "posted")
	record := `printf '%s\n' "$0" "$@" >>"$ARGV_LOG"` + "\n"
	writeShim(t, bin, "python3", record+fmt.Sprintf("exec %q \"$@\"\n", python))
	writeShim(t, bin, "openssl", record+"exit 1\n")
	writeShim(t, bin, "curl", record+`cat >"$POSTED"`+"\n")

	const secret = "s3cr3t-webhook-key"
	const event = "{\"schema_version\":1,\"state\":\"accepted\",\"title\":\"café \\\\ 100% -n\"}\n\n"
	cmd := exec.Command("sh", "notify-webhook.sh")
	cmd.Stdin = strings.NewReader(event)
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"WEBHOOK_URL=https://example.invalid/hook",
		"WEBHOOK_SECRET="+secret,
		"ARGV_LOG="+argvLog,
		"POSTED="+posted,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("notify-webhook.sh: %v\n%s", err, out)
	}

	argv, err := os.ReadFile(argvLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(argv), secret) {
		t.Fatalf("secret appears in process arguments:\n%s", argv)
	}
	if strings.Contains(string(argv), "/openssl\n") {
		t.Errorf("openssl was invoked:\n%s", argv)
	}
	body, err := os.ReadFile(posted)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != event {
		t.Fatalf("posted body = %q, want %q", body, event)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(event))
	header := "X-Signature-256: sha256=" + hex.EncodeToString(mac.Sum(nil))
	if !strings.Contains(string(argv), "\n"+header+"\n") {
		t.Fatalf("curl arguments lack %q:\n%s", header, argv)
	}
}
