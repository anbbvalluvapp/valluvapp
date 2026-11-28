package common

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"time"
	"valluvapp/logging"

	"github.com/gin-gonic/gin"
)

// GinConfig holds runtime settings for Gin
type GinConfig struct {
	Port          string
	Mode          string
	Recover       bool
	DefaultLocale string
}

const LOWER_PORT = 8280
const HIGHER_PORT = 8380

var VALID_MODES = map[string]bool{
	gin.DebugMode:   true, // "debug"
	gin.ReleaseMode: true, // "release"
	gin.TestMode:    true, // "test"
}

// Helper: Get env string with default value
func getEnv(key, defaultValue string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultValue
}

// Helper: Get env bool with default value
func getEnvAsBool(key string, defaultValue bool) bool {
	if val := os.Getenv(key); val != "" {
		b, err := strconv.ParseBool(val)
		if err == nil {
			return b
		}
	}
	return defaultValue
}

func LoggingMiddleware(namespace string, logger *logging.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		if logger.IsEnabled(namespace, logging.LevelDebug) {
			logger.Debug(namespace, "http.request.received", c.Request.Context(), c.Request.Method, c.Request.URL)
		}
		c.Next()
		latency := time.Since(start)
		statusCode := c.Writer.Status()
		clientIP := c.ClientIP()
		method := c.Request.Method
		if statusCode >= 500 {
			logger.Perf(namespace, "http.request.failed", c.Request.Context(), method, path, statusCode, latency, clientIP)
		} else {
			logger.Perf(namespace, "http.request.success", c.Request.Context(), method, path, statusCode, latency, clientIP)
		}
	}
}

func CreateGin(releaseMode string, namespace string, recover bool, logger *logging.Logger) *gin.Engine {
	gin.SetMode(releaseMode)
	gin.DefaultWriter = io.Discard
	gin.DefaultErrorWriter = io.Discard
	r := gin.New() //gin.Default()

	if namespace != "" {
		r.Use(LoggingMiddleware(namespace, logger))
	}
	if recover {
		r.Use(gin.CustomRecovery(func(c *gin.Context, recovered any) {
			stack := debug.Stack()
			msg := fmt.Sprintf("PANIC %s %s: %v\n%s", c.Request.Method, c.Request.URL.Path, recovered, stack)
			_, _ = fmt.Fprintln(os.Stderr, msg)
			if logger != nil {
				logger.Error(namespace, "http.request.panic", c.Request.Context(), msg)
			}
			c.AbortWithStatus(http.StatusInternalServerError)
		}))
	}
	return r
}
