package etcd_test

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"go.uber.org/zap"

	"go.krak3n.dev/foundation/config/etcd"
)

// FuzzSlogLogger writes whatever the fuzzer makes of a message, a name, a value
// and a count of fields, at any level, and requires that what the handler is given
// is always safe: valid, escaped, bounded, and nothing but text.
func FuzzSlogLogger(f *testing.F) {
	f.Add("message", "key", "value", uint8(2), uint8(3))
	f.Add("line\nforged", "k\r\n", "\x1b[31m", uint8(3), uint8(40))
	f.Add("\xff\xfe", "\u202e", "\x00", uint8(0), uint8(1))
	f.Add("", "", "", uint8(6), uint8(0))
	f.Add("m", "", "v", uint8(4), uint8(30))
	f.Add("%s%d%v", "%!", "{}", uint8(1), uint8(17))

	f.Fuzz(func(t *testing.T, msg, key, value string, level, count uint8) {
		logger, sink := newLogSink(slog.LevelDebug)
		l := etcd.SlogLogger(logger).With(zap.String(key, value), zap.Error(errors.New(value)))

		fields := make([]zap.Field, 0, int(count%48))

		for i := range int(count % 48) {
			switch i % 6 {
			case 0:
				fields = append(fields, zap.String(key, value))
			case 1:
				fields = append(fields, zap.ByteString(key, []byte(value)))
			case 2:
				fields = append(fields, zap.Error(errors.New(value)))
			case 3:
				fields = append(fields, zap.Any(key, map[string]string{value: value}))
			case 4:
				fields = append(fields, zap.Stringer(key, stringerOf(value)))
			default:
				fields = append(fields,
					zap.Int(key, i), zap.Bool(key, i%2 == 0), zap.Float64(key, float64(i)/3),
					zap.Uint8(key, uint8(i)), zap.Duration(key, time.Duration(i)*time.Hour),
					zap.Time(key, time.Unix(int64(i)*1e9, 0)), zap.Stringer(key, panicking{}))
			}
		}

		switch level % 7 {
		case 0:
			l.Debug(msg, fields...)
		case 1:
			l.Info(msg, fields...)
		case 2:
			l.Warn(msg, fields...)
		case 3:
			l.Error(msg, fields...)
		case 4:
			l.DPanic(msg, fields...)
		case 5:
			l.Panic(msg, fields...)
		default:
			l.Fatal(msg, fields...)
		}

		got := sink.seen()
		if len(got) != 1 {
			t.Fatalf("slog was given %d entries, want 1", len(got))
		}

		assertSafeRecord(t, got[0])
	})
}
