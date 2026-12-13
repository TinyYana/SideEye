package gui

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

const platformCmdTimeout = 4 * time.Second

// readSystemClipboard 跨平台讀取系統剪貼簿純文字。
// 優先使用 mygo 原生剪貼簿 API（無子程序閃窗），不可用時退回平台指令。
func readSystemClipboard() (string, error) {
	if data, err := mygo.Clipboard.ReadFormat(transfer.Text); err == nil {
		return string(data), nil
	}
	return readClipboardFallback(runtime.GOOS)
}

// writeSystemClipboard 跨平台寫入系統剪貼簿純文字。
func writeSystemClipboard(text string) error {
	item := transfer.NewItem(transfer.Bytes(transfer.Text, []byte(text)))
	if err := mygo.Clipboard.Write(transfer.New(item)); err == nil {
		return nil
	}
	return writeClipboardFallback(runtime.GOOS, text)
}

// openSystemURL 跨平台以系統預設瀏覽器開啟 http/https 網址。
func openSystemURL(url string) error {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return errors.New("不支援的網址格式")
	}
	if err := mygo.Shell.OpenExternal(url); err == nil {
		return nil
	}
	return openURLFallback(runtime.GOOS, url)
}

func readClipboardFallback(goos string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), platformCmdTimeout)
	defer cancel()
	switch goos {
	case "darwin":
		return runClipRead(ctx, "pbpaste")
	case "windows":
		return runClipRead(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", "Get-Clipboard -Raw")
	default:
		for _, spec := range [][]string{
			{"wl-paste", "-n"},
			{"xclip", "-o", "-selection", "clipboard"},
			{"xsel", "-ob"},
		} {
			if _, err := exec.LookPath(spec[0]); err != nil {
				continue
			}
			if out, err := runClipRead(ctx, spec[0], spec[1:]...); err == nil {
				return out, nil
			}
		}
		return "", errors.New("找不到系統剪貼簿工具")
	}
}

func writeClipboardFallback(goos, text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), platformCmdTimeout)
	defer cancel()
	switch goos {
	case "darwin":
		return runClipWrite(ctx, text, "pbcopy")
	case "windows":
		return runClipWrite(ctx, text, "powershell", "-NoProfile", "-NonInteractive", "-Command", "$input | Set-Clipboard")
	default:
		for _, spec := range [][]string{
			{"wl-copy"},
			{"xclip", "-selection", "clipboard"},
			{"xsel", "-ib"},
		} {
			if _, err := exec.LookPath(spec[0]); err != nil {
				continue
			}
			if err := runClipWrite(ctx, text, spec[0], spec[1:]...); err == nil {
				return nil
			}
		}
		return errors.New("找不到系統剪貼簿工具")
	}
}

func openURLFallback(goos, url string) error {
	ctx, cancel := context.WithTimeout(context.Background(), platformCmdTimeout)
	defer cancel()
	var cmd *exec.Cmd
	switch goos {
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", url)
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", url)
	}
	hideConsoleWindow(cmd)
	return cmd.Start()
}

func runClipRead(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	hideConsoleWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.String(), nil
}

func runClipWrite(ctx context.Context, text string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	hideConsoleWindow(cmd)
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}
