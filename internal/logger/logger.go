package logger

import (
	"fmt"
	"log"
	"strings"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// Logger 结构化日志实现，基于标准库 log；后续可替换为 zap 等后端。
type Logger struct {
	std *log.Logger
}

func New() *Logger { return &Logger{std: log.Default()} }

var _ v1.Logger = (*Logger)(nil)

func (l *Logger) Debug(msg string, fields ...v1.LogField) { l.log("DEBUG", msg, fields...) }
func (l *Logger) Info(msg string, fields ...v1.LogField)  { l.log("INFO", msg, fields...) }
func (l *Logger) Warn(msg string, fields ...v1.LogField)  { l.log("WARN", msg, fields...) }
func (l *Logger) Error(msg string, fields ...v1.LogField) { l.log("ERROR", msg, fields...) }

func (l *Logger) log(level, msg string, fields ...v1.LogField) {
	parts := make([]string, 0, len(fields)+2)
	parts = append(parts, level, msg)
	for _, f := range fields {
		parts = append(parts, fmt.Sprintf("%s=%v", f.Key, f.Value))
	}
	l.std.Println(strings.Join(parts, " "))
}
