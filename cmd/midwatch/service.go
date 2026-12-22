package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/saltbo/midwatch/internal/home"
)

const label = "dev.midwatch.core"

// service has the system keep the core running.
func service(ctx context.Context, dir home.Dir, what string) error {
	if what != "install" && what != "uninstall" {
		return fmt.Errorf("service %s? It is install or uninstall", what)
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	if err := dir.Make(); err != nil {
		return err
	}
	do := func(name string, args ...string) error {
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	switch runtime.GOOS {
	case "darwin":
		file := filepath.Join(h, "Library", "LaunchAgents", label+".plist")
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		_ = do("launchctl", "bootout", domain+"/"+label) // it may not be there
		if what == "uninstall" {
			return ignoreMissing(os.Remove(file))
		}
		if err := write(file, plist(self, dir)); err != nil {
			return err
		}
		// A service that just left may still hold its name for a moment.
		for try := 0; ; try++ {
			if err = do("launchctl", "bootstrap", domain, file); err == nil || try == 5 {
				return err
			}
			if err := do("sleep", "0.5"); err != nil {
				return err
			}
		}
	case "linux":
		file := filepath.Join(h, ".config", "systemd", "user", "midwatch.service")
		if what == "uninstall" {
			_ = do("systemctl", "--user", "disable", "--now", "midwatch")
			return ignoreMissing(os.Remove(file))
		}
		unit := fmt.Sprintf("[Unit]\nDescription=Midwatch\n\n[Service]\nExecStart=%q serve\nEnvironment=%q\nRestart=always\nRestartSec=5\nKillMode=process\n\n[Install]\nWantedBy=default.target\n", self, "MIDWATCH_HOME="+string(dir))
		if err := write(file, unit); err != nil {
			return err
		}
		return errors.Join(do("systemctl", "--user", "daemon-reload"), do("systemctl", "--user", "enable", "midwatch"), do("systemctl", "--user", "restart", "midwatch"))
	}
	return fmt.Errorf("no way to install a service on %s: run midwatch serve", runtime.GOOS)
}

func write(file, text string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(text), 0o644)
}

func ignoreMissing(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func plist(self string, dir home.Dir) string {
	esc := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	// AbandonProcessGroup lets agents that run finish their turn while the
	// core restarts; it finds them again.
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array><string>%s</string><string>serve</string></array>
  <key>EnvironmentVariables</key><dict>
    <key>MIDWATCH_HOME</key><string>%s</string>
    <key>SHELL</key><string>%s</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>AbandonProcessGroup</key><true/>
  <key>ProcessType</key><string>Interactive</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, label, esc(self), esc(string(dir)), esc(os.Getenv("SHELL")), esc(dir.Log()))
}
