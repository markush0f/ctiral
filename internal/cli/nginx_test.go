package cli_test

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ctiral/internal/cli"
)

func TestRunNginxCLI(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("CTIRAL_NGINX_CONF", filepath.Join(dir, "ctiral.nginx.conf"))

	var out strings.Builder
	var calls [][]string
	fakeNginx := func(args ...string) ([]byte, error) {
		calls = append(calls, args)
		return []byte("nginx: configuration file ok\n"), nil
	}

	if err := cli.RunNginx(&out, []string{"add", "app.example.com", "8081"}, fakeNginx); err != nil {
		t.Fatalf("add error = %v", err)
	}

	out.Reset()
	if err := cli.RunNginx(&out, []string{"list"}, fakeNginx); err != nil {
		t.Fatalf("list error = %v", err)
	}
	if !strings.Contains(out.String(), "app.example.com\t127.0.0.1:8081\tmanual") {
		t.Fatalf("unexpected list output:\n%s", out.String())
	}

	out.Reset()
	if err := cli.RunNginx(&out, []string{"render"}, fakeNginx); err != nil {
		t.Fatalf("render error = %v", err)
	}
	if !strings.Contains(out.String(), "proxy_pass http://127.0.0.1:8081;") {
		t.Fatalf("unexpected render output:\n%s", out.String())
	}

	out.Reset()
	if err := cli.RunNginx(&out, []string{"sync"}, fakeNginx); err != nil {
		t.Fatalf("sync error = %v", err)
	}
	if err := cli.RunNginx(&out, []string{"test"}, fakeNginx); err != nil {
		t.Fatalf("test error = %v", err)
	}
	if err := cli.RunNginx(&out, []string{"reload"}, fakeNginx); err != nil {
		t.Fatalf("reload error = %v", err)
	}
	wantCalls := [][]string{{"-t"}, {"-s", "reload"}, {"-t"}, {"-t"}, {"-s", "reload"}}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("nginx calls = %v; want %v", calls, wantCalls)
	}

	out.Reset()
	if err := cli.RunNginx(&out, []string{"rm", "app.example.com"}, fakeNginx); err != nil {
		t.Fatalf("rm error = %v", err)
	}
	if err := cli.RunNginx(&out, []string{"add", "not a domain", "8081"}, fakeNginx); err == nil {
		t.Fatal("expected error for invalid domain")
	}
	if err := cli.RunNginx(&out, []string{"add", "ok.example.com", "99999"}, fakeNginx); err == nil {
		t.Fatal("expected error for invalid port")
	}
	if err := cli.RunNginx(&out, []string{}, fakeNginx); err == nil {
		t.Fatal("expected usage error for empty args")
	}
}
