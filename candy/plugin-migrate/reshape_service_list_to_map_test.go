package migrate

import (
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// TestServiceListToMap covers a service list converting to DESIGN's map: the key, the merged
// packaged twin, every field the map carries, every field it does not, the environment-token
// rewrite, idempotence, and each refusal the reshape makes.
func TestServiceListToMap(t *testing.T) {
	run := func(t *testing.T, in string) (string, bool) {
		t.Helper()
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(in), &doc); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		changed := reshapeServiceListToMap(&doc)
		out, err := yaml.Marshal(&doc)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return string(out), changed
	}

	t.Run("a list becomes a map keyed by the service name, with the admitted fields", func(t *testing.T) {
		out, changed := run(t, `
description: d
service:
  - name: sshd
    exec: /usr/bin/sshd -D
    working_directory: /run/sshd
    restart: on-failure
    stop_timeout: 20
    scope: system
    env:
      PATH_DIR: "%(ENV_HOME)s/bin"
`)
		if !changed {
			t.Fatal("a list was not reshaped")
		}
		for _, want := range []string{
			"service:\n    sshd:", "exec: /usr/bin/sshd -D", "working_dir: /run/sshd",
			"restart: on_failure", `stop_timeout: 20s`, "scope: system", "PATH_DIR: $HOME/bin",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		}
		if strings.Contains(out, "working_directory") {
			t.Errorf("working_directory survived:\n%s", out)
		}
	})

	t.Run("the packaged unit and its exec twin merge into one entry", func(t *testing.T) {
		out, _ := run(t, `
service:
  - name: containerd
    exec: containerd --config /etc/containerd/config.toml
    enable: true
  - name: containerd
    use_packaged: containerd.service
    enable: true
`)
		if strings.Count(out, "containerd:") != 1 {
			t.Fatalf("the twin did not merge:\n%s", out)
		}
		if !strings.Contains(out, "exec: containerd --config") {
			t.Errorf("the exec twin's body was lost:\n%s", out)
		}
		if strings.Contains(out, "use_packaged") || strings.Contains(out, "enable") {
			t.Errorf("a dropped field survived:\n%s", out)
		}
	})

	t.Run("a later twin carries kept fields into the merged entry", func(t *testing.T) {
		out, _ := run(t, `
service:
  - name: containerd
    exec: containerd --config /etc/containerd/config.toml
  - name: containerd
    use_packaged: containerd.service
    working_directory: /run/containerd
    restart: on-failure
`)
		if !strings.Contains(out, "working_dir: /run/containerd") || !strings.Contains(out, "restart: on_failure") {
			t.Errorf("the second entry fields were lost:\n%s", out)
		}
	})

	t.Run("a packaged entry alone becomes an entry with no exec", func(t *testing.T) {
		out, _ := run(t, `
service:
  - name: sddm
    use_packaged: sddm.service
    enable: true
`)
		if !strings.Contains(out, "sddm: {}") && !strings.Contains(out, "sddm:\n") {
			t.Errorf("the packaged entry lost its key:\n%s", out)
		}
		if strings.Contains(out, "use_packaged") {
			t.Errorf("use_packaged survived:\n%s", out)
		}
	})

	t.Run("type oneshot becomes restart never, and the fields #Service does not carry are dropped", func(t *testing.T) {
		out, _ := run(t, `
service:
  - name: prep
    exec: /bin/prep
    type: oneshot
    priority: 10
    stdout: journal
    start_sec: 5
    exit_code: "0"
`)
		if !strings.Contains(out, "restart: never") {
			t.Errorf("oneshot did not become restart: never:\n%s", out)
		}
		for _, gone := range []string{"type:", "priority:", "stdout:", "start_sec:", "exit_code:"} {
			if strings.Contains(out, gone) {
				t.Errorf("%q survived:\n%s", gone, out)
			}
		}
	})

	t.Run("restart no becomes never and a .target after word loses its suffix", func(t *testing.T) {
		out, _ := run(t, `
service:
  - name: k3s
    exec: /bin/k3s
    restart: no
    after: [network-online.target]
`)
		if !strings.Contains(out, "restart: never") || !strings.Contains(out, "- network-online") || strings.Contains(out, "network-online.target") {
			t.Errorf("restart/after not mapped:\n%s", out)
		}
	})

	t.Run("a numeric user is the box user and is dropped", func(t *testing.T) {
		out, _ := run(t, `
service:
  - name: herdr
    exec: /bin/herdr
    user: 1000
`)
		if strings.Contains(out, "user:") {
			t.Errorf("a numeric user survived into #Name:\n%s", out)
		}
	})

	t.Run("a quoted bare number still gets its unit, and a quoted numeric user is still the box user", func(t *testing.T) {
		out, _ := run(t, `
service:
  - name: idle
    exec: /bin/sleep infinity
    stop_timeout: "45"
    user: "1000"
`)
		if !strings.Contains(out, `stop_timeout: 45s`) {
			t.Errorf("a quoted bare number did not become a duration:\n%s", out)
		}
		if strings.Contains(out, "user:") {
			t.Errorf("a quoted numeric user survived into #Name:\n%s", out)
		}
	})

	t.Run("the start hooks are dropped with the fields #Service does not carry", func(t *testing.T) {
		out, _ := run(t, `
service:
  - name: k3s
    exec: /bin/k3s
    exec_start_pre: [/bin/clock.sh]
    exec_start_post: ["-/bin/heal.sh"]
`)
		for _, gone := range []string{"exec_start_pre", "exec_start_post"} {
			if strings.Contains(out, gone) {
				t.Errorf("%q survived:\n%s", gone, out)
			}
		}
	})

	t.Run("an absolute working_directory is rewritten like every other service string", func(t *testing.T) {
		out, _ := run(t, `
service:
  - name: svc
    exec: /bin/svc
    working_directory: /opt/%(ENV_NAME)s/data
`)
		if !strings.Contains(out, "working_dir: /opt/$NAME/data") {
			t.Errorf("an absolute working_directory kept its specifier:\n%s", out)
		}
	})

	t.Run("every environment token becomes its shell form, and another specifier is refused", func(t *testing.T) {
		out, _ := run(t, `
service:
  - name: svc
    exec: "%(ENV_HOME)s/bin/svc --path %(ENV_PATH)s"
`)
		if !strings.Contains(out, "$HOME/bin/svc --path $PATH") {
			t.Errorf("the environment tokens were not rewritten:\n%s", out)
		}
		assertPanic(t, "%(program_name)s", func() {
			run(t, "service:\n  - name: svc\n    exec: \"%(program_name)s --x\"\n")
		})
	})

	t.Run("a service the candy does not enable is refused, not enabled", func(t *testing.T) {
		assertPanic(t, "enable: false", func() {
			run(t, "service:\n  - name: svc\n    exec: /bin/svc\n    enable: false\n")
		})
	})

	t.Run("a map keyed by name is left alone", func(t *testing.T) {
		in := "service:\n  sshd:\n    exec: /usr/bin/sshd -D\n"
		if _, changed := run(t, in); changed {
			t.Error("a current-form map was reshaped")
		}
		var before, after any
		_ = yaml.Unmarshal([]byte(in), &before)
		out, _ := run(t, in)
		_ = yaml.Unmarshal([]byte(out), &after)
		if !reflect.DeepEqual(before, after) {
			t.Errorf("the value changed:\n%s", out)
		}
	})

	t.Run("a distro-filtered entry is refused with its home named", func(t *testing.T) {
		assertPanic(t, "os_override", func() {
			run(t, "service:\n  - name: buildkit\n    use_packaged: buildkit.service\n    distro: [arch]\n")
		})
	})

	t.Run("a home-relative working_directory is refused", func(t *testing.T) {
		assertPanic(t, "home-relative", func() {
			run(t, "service:\n  - name: comfyui\n    exec: /opt/run\n    working_directory: \"%(ENV_HOME)s/ComfyUI\"\n")
		})
	})
}

func assertPanic(t *testing.T, want string, f func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("no refusal; want a panic naming %q", want)
		}
		if msg, _ := r.(string); !strings.Contains(msg, want) {
			t.Errorf("refusal %q does not name %q", r, want)
		}
	}()
	f()
}
