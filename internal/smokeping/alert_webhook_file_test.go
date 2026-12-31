package smokeping

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadAlertWebhooks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "webhooks")
	if err := os.WriteFile(path, []byte("https://example.test/one?token=secret\nhttps://example.test/two\n"), 0600); err != nil {
		t.Fatal(err)
	}
	webhooks, err := ReadAlertWebhooks(path)
	if err != nil || len(webhooks) != 2 {
		t.Fatalf("read webhook destinations: %d (%v)", len(webhooks), err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAlertWebhooks(link); err == nil {
		t.Fatal("accepted a symlink")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAlertWebhooks(path); err == nil {
		t.Fatal("accepted a non-private file")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("https://example.test/?token=secret\nhttps://example.test/?token=secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAlertWebhooks(path); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("duplicate endpoint accepted or secret leaked: %v", err)
	}
}
