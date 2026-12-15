package web

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// Resolve once in the parent. A configured wrapper may never silently fall back to go.
func (c *Config) resolveBwrap() error {
	unavailable := errors.New("SIDEEYE_WEB_BWRAP_BIN 需要可執行的 Linux bwrap")
	if runtime.GOOS != "linux" {
		if c.RequireBwrap || c.BwrapBin != "" {
			return unavailable
		}
		return nil
	}
	bin := c.BwrapBin
	if bin == "" {
		if _, err := os.Lstat("/usr/bin/bwrap"); !os.IsNotExist(err) {
			bin = "/usr/bin/bwrap"
		} else {
			bin = "bwrap"
		}
	}
	p, err := exec.LookPath(bin)
	if err != nil {
		if !c.RequireBwrap && c.BwrapBin == "" && errors.Is(err, exec.ErrNotFound) {
			return nil
		}
		return unavailable
	}
	if !filepath.IsAbs(p) {
		return unavailable
	}
	c.BwrapBin = p
	return nil
}

func (c Config) checkBwrap() error {
	if c.BwrapBin == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.BwrapBin, "--version")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	if cmd.Run() != nil {
		return errors.New("bwrap --version 檢查失敗")
	}
	return nil
}
