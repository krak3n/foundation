package etcd

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"go.krak3n.dev/foundation/internal/safetext"
)

// The limits of what the client's log may put in front of a handler. The text is
// the cluster's to write, so none of it is let through unbounded.
const (
	maxLogMessage = 1024
	maxLogValue   = 256
	maxLogName    = 64
	maxLogFields  = 16
)

// slogLogger is a zap logger that writes to l, or says nothing for a nil l. Panic
// and Fatal are an entry like the rest: a client's log call must not panic the
// program or end it.
func slogLogger(l *slog.Logger) *zap.Logger {
	if l == nil {
		return zap.NewNop()
	}

	return zap.New(
		slogCore{handler: l.Handler()},
		zap.WithPanicHook(continueAfter{}),
		zap.WithFatalHook(continueAfter{}),
		// zap writes what a core's Write returns as an error to its error output,
		// unescaped and unbounded, and a handler's error can quote what was logged.
		zap.ErrorOutput(zapcore.AddSync(io.Discard)),
	)
}

// continueAfter is a hook that does nothing after Panic and Fatal are written.
// zap does not accept its own [zapcore.WriteThenNoop] for them (it takes a nil or
// that hook to mean the default, which panics or exits), so it is a hook of our own.
type continueAfter struct{}

func (continueAfter) OnWrite(*zapcore.CheckedEntry, []zapcore.Field) {}

// slogCore is a zapcore.Core that hands each entry to a slog handler, made safe.
// It is immutable: With makes another, so it is safe for any number of goroutines.
type slogCore struct {
	handler slog.Handler

	// fields are those added with With, at most maxLogFields (more can never be
	// written, so they are not kept). They are text only once an entry is written,
	// so a value is never formatted for a logger that writes nothing.
	fields []zapcore.Field
}

func (c slogCore) Enabled(level zapcore.Level) (ok bool) {
	// A handler that panics is the program's, and a log call is no place to say so.
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()

	return c.handler.Enabled(context.Background(), slogLevel(level))
}

func (c slogCore) With(fields []zapcore.Field) zapcore.Core {
	room := maxLogFields - len(c.fields)
	if room <= 0 || len(fields) == 0 {
		return c
	}

	c.fields = append(slices.Clone(c.fields), fields[:min(room, len(fields))]...)

	return c
}

func (c slogCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(ent.Level) {
		return ce.AddCore(ent, c)
	}

	return ce
}

// Write never fails: an error from the handler is dropped, as is a panic (see
// Enabled), because zap prints the error of a core to the standard error, and it can
// quote what was logged.
func (c slogCore) Write(ent zapcore.Entry, fields []zapcore.Field) error {
	defer func() {
		_ = recover()
	}()

	attrs := appendAttrs(make([]slog.Attr, 0, maxLogFields), c.fields)
	attrs = appendAttrs(attrs, fields)

	r := slog.NewRecord(ent.Time, slogLevel(ent.Level), safetext.Clip(ent.Message, maxLogMessage), 0)
	r.AddAttrs(attrs...)

	_ = c.handler.Handle(context.Background(), r)

	return nil
}

func (slogCore) Sync() error { return nil }

// slogLevel is the level of slog that a level of zap is written at. The levels
// that end a program in zap (Panic, Fatal) are errors here, since they don't.
func slogLevel(level zapcore.Level) slog.Level {
	switch {
	case level <= zapcore.DebugLevel:
		return slog.LevelDebug
	case level == zapcore.InfoLevel:
		return slog.LevelInfo
	case level == zapcore.WarnLevel:
		return slog.LevelWarn
	default:
		return slog.LevelError
	}
}

// appendAttrs adds the fields to attrs as text, until there are maxLogFields. A
// field with no name, or that can't be shown, is left out and does not count.
func appendAttrs(attrs []slog.Attr, fields []zapcore.Field) []slog.Attr {
	for _, f := range fields {
		if len(attrs) >= maxLogFields {
			break
		}

		if f.Key == "" {
			continue
		}

		if text, ok := fieldText(f); ok {
			attrs = append(attrs, slog.String(safetext.Clip(f.Key, maxLogName), safetext.Clip(text, maxLogValue)))
		}
	}

	return attrs
}

// fieldText is the text of a field. A number, a boolean, a time, a duration, an
// error or a Stringer is shown as its text, and anything else (a map, a list, a
// struct, an object, bytes that are not text) by its type alone: nothing is
// opened or formatted, since the formatting of a value that holds itself never
// ends, and what is inside is not the log's to say. It is false for what has no
// text, and for a value that panics.
func fieldText(f zapcore.Field) (text string, ok bool) {
	defer func() {
		if recover() != nil {
			text, ok = "", false
		}
	}()

	switch f.Type {
	case zapcore.SkipType, zapcore.NamespaceType:
		return "", false
	case zapcore.StringType:
		return f.String, true
	case zapcore.ByteStringType:
		b, _ := f.Interface.([]byte)

		return string(b), true
	case zapcore.BoolType:
		return strconv.FormatBool(f.Integer == 1), true
	case zapcore.Int64Type, zapcore.Int32Type, zapcore.Int16Type, zapcore.Int8Type:
		return strconv.FormatInt(f.Integer, 10), true
	case zapcore.Uint64Type, zapcore.Uint32Type, zapcore.Uint16Type, zapcore.Uint8Type, zapcore.UintptrType:
		return strconv.FormatUint(uint64(f.Integer), 10), true
	case zapcore.Float64Type:
		return strconv.FormatFloat(math.Float64frombits(uint64(f.Integer)), 'g', -1, 64), true
	case zapcore.Float32Type:
		return strconv.FormatFloat(float64(math.Float32frombits(uint32(f.Integer))), 'g', -1, 32), true
	case zapcore.DurationType:
		return time.Duration(f.Integer).String(), true
	case zapcore.TimeType:
		loc, _ := f.Interface.(*time.Location)
		if loc == nil {
			loc = time.UTC
		}

		return time.Unix(0, f.Integer).In(loc).Format(time.RFC3339Nano), true
	case zapcore.TimeFullType:
		t, _ := f.Interface.(time.Time)

		return t.Format(time.RFC3339Nano), true
	case zapcore.ErrorType:
		err, isErr := f.Interface.(error)
		if !isErr {
			return "", false
		}

		return err.Error(), true
	case zapcore.StringerType:
		s, isStringer := f.Interface.(fmt.Stringer)
		if !isStringer {
			return "", false
		}

		return s.String(), true
	default:
		return fmt.Sprintf("%T", f.Interface), true
	}
}
