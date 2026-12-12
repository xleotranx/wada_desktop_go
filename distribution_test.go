package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func readYAML(t *testing.T, path string, target any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = yaml.Unmarshal(data, target); err != nil {
		t.Fatal(err)
	}
}

func TestDistributionWorkflows(t *testing.T) {
	pinned := regexp.MustCompile(`^[^@]+@[0-9a-f]{40}$`)
	for _, name := range []string{"check", "release"} {
		var workflow struct {
			Permissions map[string]string
			Jobs        map[string]struct {
				Permissions map[string]string
				Steps       []struct {
					Uses, Run string
					With      map[string]string
				}
			}
		}
		readYAML(t, ".github/workflows/"+name+".yml", &workflow)
		if workflow.Permissions["contents"] != "read" || len(workflow.Permissions) != 1 {
			t.Errorf("%s default permissions %v", name, workflow.Permissions)
		}
		var dmg, frozen, arm bool
		for job, spec := range workflow.Jobs {
			for scope, access := range spec.Permissions {
				allowed := name == "release" && (job == "publish" && scope == "contents" || job == "docker-images" && scope == "packages")
				if access == "write" && !allowed {
					t.Errorf("%s/%s can write %s", name, job, scope)
				}
			}
			qemu := false
			for _, step := range spec.Steps {
				if step.Uses != "" && !pinned.MatchString(step.Uses) {
					t.Errorf("%s/%s unpinned action %s", name, job, step.Uses)
				}
				action, _, _ := strings.Cut(step.Uses, "@")
				switch action {
				case "actions/checkout":
					if step.With["persist-credentials"] != "false" {
						t.Errorf("%s/%s retains credentials", name, job)
					}
				case "docker/setup-qemu-action":
					qemu = true
				case "docker/build-push-action":
					if strings.Contains(step.With["platforms"], "linux/arm64") {
						arm = true
						if !qemu {
							t.Errorf("%s builds arm64 before QEMU", job)
						}
					}
				case "actions/upload-artifact":
					if job == "desktop-macos" {
						dmg = step.With["path"] == "build/*.dmg"
					}
				}
				if strings.Contains(step.Run, "pnpm --dir web install") {
					if !strings.Contains(step.Run, "install --frozen-lockfile") {
						t.Errorf("%s/%s mutable install", name, job)
					}
					frozen = true
				}
			}
		}
		if !frozen || name == "release" && (!dmg || !arm) {
			t.Errorf("%s missing build steps (web=%t dmg=%t arm=%t)", name, frozen, dmg, arm)
		}
	}
	var policy map[string]any
	readYAML(t, "web/pnpm-workspace.yaml", &policy)
	if policy["strictDepBuilds"] != true {
		t.Error("dependency builds must require approval")
	}
}

func TestComposeDefaults(t *testing.T) {
	var config struct {
		Services map[string]struct {
			Ports       []string
			Environment map[string]string
			Healthcheck struct{ Test []string }
		}
	}
	readYAML(t, "docker/compose.yml", &config)
	for service, variable := range map[string]string{"wada-relay": "WADA_RELAY_BIND", "wadad": "WADA_DAEMON_BIND"} {
		ports := config.Services[service].Ports
		if len(ports) == 0 {
			t.Errorf("%s missing ports", service)
		}
		for _, port := range ports {
			if !strings.HasPrefix(port, "${"+variable+":-127.0.0.1}:") {
				t.Errorf("%s exposed by default on %s", service, port)
			}
		}
	}
	if config.Services["wadad"].Environment["WADA_PASSWORD"] != "${WADA_PASSWORD:-}" {
		t.Error("daemon password must default to empty")
	}
	if !slices.Equal(config.Services["wada-relay"].Healthcheck.Test, []string{"CMD", "/wada-relay", "-check", "http://127.0.0.1:8787/healthz"}) {
		t.Error("wrong relay health probe")
	}
}

func TestRelayRuntimeImage(t *testing.T) {
	data, err := os.ReadFile("docker/Dockerfile.relay")
	if err != nil {
		t.Fatal(err)
	}
	var base, user string
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch strings.ToUpper(fields[0]) {
		case "FROM":
			base, user = fields[1], ""
		case "USER":
			user = fields[1]
		}
	}
	if !regexp.MustCompile(`@sha256:[0-9a-f]{64}$`).MatchString(base) || user != "65532:65532" {
		t.Errorf("unexpected runtime %q as %q", base, user)
	}
}
