package server

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/bestruirui/octopus/internal/conf"
	_ "github.com/bestruirui/octopus/internal/server/handlers"
	"github.com/bestruirui/octopus/internal/server/middleware"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/bestruirui/octopus/internal/server/router"
	"github.com/bestruirui/octopus/static"
	"github.com/charmbracelet/log"
	"github.com/gin-gonic/gin"
)

var httpSrv http.Server

// sanitizedRecoveryWriter 在 Gin 打印 panic 请求转储前屏蔽 x-api-key 与 Authorization 凭据。
type sanitizedRecoveryWriter struct {
	dst io.Writer
}

func (w sanitizedRecoveryWriter) Write(p []byte) (int, error) {
	lines := bytes.Split(p, []byte("\n"))
	for i, line := range lines {
		lower := strings.ToLower(string(line))
		if strings.HasPrefix(lower, "x-api-key:") || strings.HasPrefix(lower, "authorization:") {
			if colon := bytes.IndexByte(line, ':'); colon >= 0 {
				lines[i] = append(append([]byte{}, line[:colon+1]...), []byte(" [REDACTED]")...)
			}
		}
	}
	sanitized := bytes.Join(lines, []byte("\n"))
	if _, err := w.dst.Write(sanitized); err != nil {
		return 0, err
	}
	return len(p), nil
}

func Start() error {
	if conf.IsDebug() {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	r.Use(gin.CustomRecoveryWithWriter(sanitizedRecoveryWriter{dst: os.Stderr}, func(c *gin.Context, _ any) {
		if !c.Writer.Written() {
			resp.Error(c, http.StatusInternalServerError, resp.ErrInternalServer)
		}
		c.Abort()
	}))

	if conf.IsDebug() {
		r.Use(middleware.Logger())
	}
	r.Use(middleware.Cors())
	r.Use(middleware.StaticEmbed("/", static.StaticFS))

	if err := router.RegisterAll(r); err != nil {
		return err
	}

	httpSrv.Addr = fmt.Sprintf("%s:%d", conf.AppConfig.Server.Host, conf.AppConfig.Server.Port)
	httpSrv.Handler = r
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Errorf("http server listen and serve error: %v", err)
		}
	}()
	return nil
}

func Close() error {
	return httpSrv.Close()
}
