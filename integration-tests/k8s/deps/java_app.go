package deps

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/grafana/alloy/integration-tests/k8s/harness"
	"github.com/grafana/alloy/integration-tests/k8s/util"
)

//go:embed manifests/java-app.yaml
var javaAppManifest string

const (
	javaAppSelector = "component=java-app"
)

// JavaApp installs a JVM serving HTTP on port 8080 as the "java-app" Service,
// and a client that sends it a request every second.
type JavaApp struct {
	opts      JavaAppOptions
	installed bool
}

type JavaAppOptions struct {
	Namespace string
}

func NewJavaApp(opts JavaAppOptions) *JavaApp {
	return &JavaApp{opts: opts}
}

func (j *JavaApp) Name() string { return "java-app" }

func (j *JavaApp) Install(ctx *harness.TestContext) error {
	if j.opts.Namespace == "" {
		return fmt.Errorf("java-app namespace is required")
	}
	if err := ensureKindImages(javaAppManifest); err != nil {
		return err
	}
	j.installed = true
	if err := util.Step("apply java-app manifest", func() error {
		return harness.ApplyManifest(j.opts.Namespace, javaAppManifest)
	}); err != nil {
		return err
	}
	if err := util.Step("wait for java-app pods ready", func() error {
		return harness.WaitForReady(j.opts.Namespace, javaAppSelector)
	}); err != nil {
		return err
	}

	// SIGQUIT makes the JVM print a thread dump to its stdout, which shows whether the server
	// is stuck. Unlike jcmd, it doesn't need the JVM's attach listener, which a stuck Java
	// agent attach can block.
	ctx.AddDiagnosticHook("java-app thread dump and logs", func(c context.Context) error {
		return harness.RunDiagnosticCommands(c, [][]string{
			{"kubectl", "--namespace", j.opts.Namespace, "exec", "deploy/java-app", "--", "sh", "-c", "kill -QUIT 1 && sleep 1"},
			{"kubectl", "--namespace", j.opts.Namespace, "logs", "-l", javaAppSelector, "--prefix", "--all-containers=true", "--tail", "300"},
		})
	})
	return nil
}

func (j *JavaApp) Cleanup() {
	if !j.installed {
		return
	}
	_ = harness.DeleteManifest(j.opts.Namespace, javaAppManifest)
}
