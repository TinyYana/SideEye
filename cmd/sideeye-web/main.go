// Command sideeye-web 啟動 SideEye 公開互動 Web 體驗殼。
// 單向引用 internal/web 與核心套件，嚴禁 cmd/sideeye 反向引用本命令。
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/TinyYana/SideEye/internal/web"
)

func main() {
	os.Exit(runArgs(os.Args[1:], startupEnv(), os.Stderr))
}

// Capture the only key consumed by ConfigFromEnv before any subprocess starts.
func startupEnv() func(string) string {
	key := os.Getenv("LLM_API_KEY")
	for _, name := range []string{"LLM_API_KEY", "OPENAI_API_KEY"} {
		_ = os.Unsetenv(name)
	}
	return func(name string) string {
		if name == "LLM_API_KEY" {
			return key
		}
		return os.Getenv(name)
	}
}

func run(getenv func(string) string, stderr io.Writer) int {
	return runArgs(nil, getenv, stderr)
}

func runArgs(args []string, getenv func(string) string, stderr io.Writer) int {
	if len(args) > 0 {
		switch {
		case args[0] == "--check-go-sandbox":
			if len(args) != 2 {
				fmt.Fprintln(stderr, "需要單一工作區路徑")
				return 2
			}
			if err := web.CheckGoSandbox(args[1]); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			return 0
		case args[0] == "--check-env" || args[0] == "check-env":
			if len(args) > 1 {
				fmt.Fprintf(stderr, "sideeye-web: %s 不接受額外參數\n", args[0])
				return 1
			}
			if err := web.CheckEnv(getenv, stderr); err != nil {
				fmt.Fprintf(stderr, "sideeye-web check-env: 失敗：%v\n", err)
				return 1
			}
			return 0
		case args[0] == "--export-static":
			if len(args) != 2 || strings.TrimSpace(args[1]) == "" {
				fmt.Fprintln(stderr, "sideeye-web: --export-static 需要單一輸出目錄參數（用法：sideeye-web --export-static <dir>）")
				return 2
			}
			return runExportStatic(args[1], stderr)
		case strings.HasPrefix(args[0], "--export-static="):
			if len(args) != 1 {
				fmt.Fprintln(stderr, "sideeye-web: --export-static 不接受額外參數")
				return 2
			}
			dir := strings.TrimPrefix(args[0], "--export-static=")
			if strings.TrimSpace(dir) == "" {
				fmt.Fprintln(stderr, "sideeye-web: --export-static 需要非空輸出目錄路徑")
				return 2
			}
			return runExportStatic(dir, stderr)
		default:
			fmt.Fprintf(stderr, "sideeye-web: 不支援的參數 %q（可用旗標：--check-env、--export-static <dir>）\n", args[0])
			return 2
		}
	}

	cfg, err := web.ConfigFromEnv(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye-web: 設定不合法：%v\n", err)
		return 2
	}
	cfg.LogWriter = stderr
	srv, err := web.NewServer(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye-web: 初始化伺服器失敗：%v\n", err)
		return 1
	}
	defer srv.Close()

	httpSrv := srv.HTTPServer()
	ln, err := net.Listen("tcp", httpSrv.Addr)
	if err != nil {
		fmt.Fprintf(stderr, "sideeye-web: 監聽 %s 失敗：%v\n", httpSrv.Addr, err)
		return 1
	}

	mode := "replay-only"
	if cfg.LLM != nil {
		mode = "replay_fallback"
		if _, _, ompErr := web.CheckOmpEnv(cfg); ompErr == nil && cfg.OmpBin != "" {
			mode = "live_omp"
		}
	}
	fmt.Fprintf(stderr, "sideeye-web: 監聽 http://%s（mode=%s, ip_limit=%d/day, global_limit=%d/day）\n",
		ln.Addr().String(), mode, cfg.IPDailyLimit, cfg.GlobalDailyLimit)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return serveUntilSignal(ctx, httpSrv, ln, stderr)
}

func runExportStatic(outDir string, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := web.ExportStatic(ctx, outDir, web.ExportStaticOptions{}); err != nil {
		fmt.Fprintf(stderr, "sideeye-web export-static: 失敗：%v\n", err)
		return 1
	}
	fmt.Fprintf(stderr, "sideeye-web export-static: 已匯出純靜態離線目錄 %s\n", outDir)
	return 0
}

func serveUntilSignal(ctx context.Context, httpSrv *http.Server, ln net.Listener, stderr io.Writer) int {
	errCh := make(chan error, 1)
	go func() {
		errCh <- httpSrv.Serve(ln)
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "sideeye-web: 伺服器異常中止：%v\n", err)
			return 1
		}
		return 0
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			fmt.Fprintf(stderr, "sideeye-web: 關閉伺服器失敗：%v\n", err)
			return 1
		}
		<-errCh
		return 0
	}
}
