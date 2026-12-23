// Command midwatch is the core: it runs the fleets of this machine, and is the
// tool their captains work with.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/home"
)

// version is set by the release build.
var version = "dev"

var releaseVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// currentVersion returns the version embedded by a release build. go install
// supplies the module version through build info; pseudo versions and dirty
// builds deliberately remain dev so they cannot trigger an app downgrade.
func currentVersion() string {
	if version != "dev" {
		return version
	}
	bi, ok := debug.ReadBuildInfo()
	return versionFromBuildInfo(bi, ok)
}

func versionFromBuildInfo(bi *debug.BuildInfo, ok bool) string {
	if ok && bi.Main.Version != "" && releaseVersion.MatchString(bi.Main.Version) {
		return strings.TrimPrefix(bi.Main.Version, "v")
	}
	return "dev"
}

const usage = `Midwatch keeps your projects while you sleep.

  midwatch serve                 run the core here
  midwatch service install       run it in the background, now and after each login
  midwatch service uninstall     stop that
  midwatch status                show what is going on, as JSON
  midwatch mw [--fleet name] …   what captains and crews use, and their owner can: midwatch mw help
  midwatch call <op> [json]      ask the core for anything the app can
  midwatch version

Its data is in ~/.midwatch, or where MIDWATCH_HOME says.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "midwatch:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		_, err := io.WriteString(out, usage)
		return err
	}
	dir, err := home.Default()
	if err != nil {
		return err
	}
	_ = newBoundedLog(os.Stderr, dir.Log(), maxLogSize).Trim()
	switch args[0] {
	case "serve":
		return serve(ctx, dir)
	case "service":
		if len(args) != 2 {
			return errors.New("service install, or service uninstall")
		}
		return service(ctx, dir, args[1])
	case "status":
		return call(ctx, dir, out, "state", nil)
	case "call":
		if len(args) < 2 {
			return errors.New("call what?")
		}
		body := json.RawMessage("{}")
		if len(args) > 2 {
			body = json.RawMessage(strings.Join(args[2:], " "))
			if !json.Valid(body) {
				return errors.New("the arguments are not JSON")
			}
		}
		return call(ctx, dir, out, args[1], body)
	case "mw":
		return mw(ctx, dir, args[1:], in, out)
	case "version", "--version":
		_, err := fmt.Fprintln(out, currentVersion())
		return err
	case "help", "--help", "-h":
		_, err := io.WriteString(out, usage)
		return err
	}
	return fmt.Errorf("there is no command %q; see midwatch help", args[0])
}

func call(ctx context.Context, dir home.Dir, out io.Writer, op string, args any) error {
	c, err := api.Dial(dir, "")
	if err != nil {
		return err
	}
	if args == nil {
		args = struct{}{}
	}
	var res json.RawMessage
	if err := c.Call(ctx, op, args, &res); err != nil {
		return err
	}
	if string(res) == "{}" {
		_, err = fmt.Fprintln(out, "done")
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(res)
}
