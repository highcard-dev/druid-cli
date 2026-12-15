package logger

import (
	"os"

	"go.uber.org/zap/zapcore"
)

func WithCLILogging() LoggerOptionsFunc {
	return func(options *LoggerOptions) error {
		options.withCLILogging = true
		return nil
	}
}

func newCLIEncoder(level zapcore.Level) zapcore.Core {
	encoder := zapcore.EncoderConfig{
		MessageKey:       "message",
		LevelKey:         "level",
		ConsoleSeparator: "  ",
		EncodeLevel:      zapcore.CapitalLevelEncoder,
	}
	return zapcore.NewCore(zapcore.NewConsoleEncoder(encoder), zapcore.Lock(os.Stderr), level)
}
