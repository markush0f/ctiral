package cli_test

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ctiral/internal/cli"
	"ctiral/internal/config"
)

func TestRunCheck(t *testing.T) {
	t.Chdir(t.TempDir())
	origTimeout := cli.CheckTimeout
	cli.CheckTimeout = 500 * time.Millisecond
	t.Cleanup(func() { cli.CheckTimeout = origTimeout })

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()
	_, okPort, _ := net.SplitHostPort(strings.TrimPrefix(okSrv.URL, "http://"))

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer errSrv.Close()
	_, errPort, _ := net.SplitHostPort(strings.TrimPrefix(errSrv.URL, "http://"))

	// Raw non-HTTP TCP listener to verify TCP fallback.
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcpLn.Close()
	go func() {
		for {
			conn, err := tcpLn.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte("NOT_HTTP\n"))
			conn.Close()
		}
	}()
	_, tcpPort, _ := net.SplitHostPort(tcpLn.Addr().String())

	if err := config.SaveState(config.StateFile, config.AppState{
		Repos:        []string{"owner/web"},
		Ports:        map[string]string{"owner/web": okPort + ":80"},
		Healthchecks: map[string]string{"owner/web": "/health"},
	}); err != nil {
		t.Fatal(err)
	}

	psOutput := strings.Join([]string{
		fmt.Sprintf("owner-web\tctiral-owner-web:1\tUp 2 hours\t127.0.0.1:%s->80/tcp", okPort),
		fmt.Sprintf("api\tapi:latest\tUp 10m\t127.0.0.1:%s->8080/tcp", errPort),
		fmt.Sprintf("redis\tredis:7\tUp 1h\t127.0.0.1:%s->6379/tcp", tcpPort),
		"stopped-app\tnginx\tExited (0) 5m ago\t127.0.0.1:9999->80/tcp",
		"worker\tworker:1\tUp 3h\t",
	}, "\n") + "\n"

	fakePodman := func(args ...string) ([]byte, error) {
		return []byte(psOutput), nil
	}

	t.Run("all apps report mixed statuses", func(t *testing.T) {
		var out strings.Builder
		err := cli.Run(&out, []string{"check"}, fakePodman)
		if err == nil || !strings.Contains(err.Error(), "2 aplicación(es) no responden") {
			t.Fatalf("err = %v; want 2 failing apps", err)
		}
		got := out.String()
		for _, want := range []string{
			"APP\tESTADO\tDESTINO\tDETALLE",
			fmt.Sprintf("owner-web\tOK\thttp://127.0.0.1:%s/health\tHTTP 200", okPort),
			fmt.Sprintf("api\tERROR\thttp://127.0.0.1:%s/\tHTTP 503", errPort),
			fmt.Sprintf("redis\tOK\t127.0.0.1:%s\tTCP", tcpPort),
			"stopped-app\tDETENIDO\t-\tExited (0) 5m ago",
			"worker\tSIN_PUERTO\t-\tUp 3h",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("output missing %q\ngot:\n%s", want, got)
			}
		}
	})

	t.Run("filter by repo passes when healthy", func(t *testing.T) {
		var out strings.Builder
		if err := cli.Run(&out, []string{"check", "owner/web"}, fakePodman); err != nil {
			t.Fatalf("unexpected err = %v\nout:\n%s", err, out.String())
		}
		if !strings.Contains(out.String(), "owner-web\tOK") || strings.Contains(out.String(), "stopped-app") {
			t.Fatalf("unexpected output:\n%s", out.String())
		}
	})

	t.Run("unknown app returns error", func(t *testing.T) {
		var out strings.Builder
		err := cli.Run(&out, []string{"check", "no-existe"}, fakePodman)
		if err == nil || !strings.Contains(err.Error(), "no encontrada") {
			t.Fatalf("err = %v; want not found", err)
		}
	})

	t.Run("rejects extra args", func(t *testing.T) {
		var out strings.Builder
		err := cli.Run(&out, []string{"check", "a", "b"}, fakePodman)
		if err == nil || !strings.Contains(err.Error(), "uso: ctiral check") {
			t.Fatalf("err = %v; want usage error", err)
		}
	})
}
