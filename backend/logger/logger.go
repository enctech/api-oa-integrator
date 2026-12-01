package logger

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/sqlc-dev/pqtype"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"os"
)

type logEntry struct {
	level     string
	message   string
	fields    []byte // JSON, marshalled when logged so later map changes do not race
	timestamp time.Time
}

type LogBatcher struct {
	buffer     []logEntry
	mu         sync.Mutex
	batchSize  int
	flushTimer *time.Timer
	flushDelay time.Duration
	db         *sql.DB
}

var (
	batcher     *LogBatcher
	batcherOnce sync.Once
)

// InitBatcher initializes the log batcher (call once at startup)
func InitBatcher(db *sql.DB, batchSize int, flushDelay time.Duration) {
	batcherOnce.Do(func() {
		if db == nil {
			fmt.Printf("[LOG_BATCHER] WARNING: InitBatcher called with nil db - logs will NOT be persisted to database\n")
		}
		batcher = &LogBatcher{
			buffer:     make([]logEntry, 0, batchSize),
			batchSize:  batchSize,
			flushDelay: flushDelay,
			db:         db,
		}
	})
}

// Shutdown flushes remaining logs and stops the batcher
func Shutdown() {
	if batcher != nil {
		batcher.flush()
	}
}

func (b *LogBatcher) add(entry logEntry) {
	var shouldFlush bool

	b.mu.Lock()
	b.buffer = append(b.buffer, entry)

	// One timer per batch, armed by its first entry, so a log line costs no
	// timer allocation and a busy stream still flushes within flushDelay.
	if len(b.buffer) == 1 {
		b.flushTimer = time.AfterFunc(b.flushDelay, b.flush)
	}

	if len(b.buffer) >= b.batchSize {
		b.flushTimer.Stop()
		shouldFlush = true
	}
	b.mu.Unlock()

	// The caller is often an OA request or a vendor call: never make it wait
	// on the insert.
	if shouldFlush {
		go b.flush()
	}
}

func (b *LogBatcher) flush() {
	b.mu.Lock()
	if len(b.buffer) == 0 {
		b.mu.Unlock()
		return
	}

	// Copy buffer and clear it
	entries := make([]logEntry, len(b.buffer))
	copy(entries, b.buffer)
	b.buffer = b.buffer[:0]
	b.mu.Unlock()

	// Insert in batch
	if b.db == nil {
		fmt.Printf("[LOG_BATCHER] WARNING: db is nil, skipping insert of %d entries\n", len(entries))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	err := b.bulkInsert(ctx, entries)
	if err != nil {
		fmt.Printf("[LOG_BATCHER] ERROR: failed to batch insert logs: %v\n", err)
	}
}

func (b *LogBatcher) bulkInsert(ctx context.Context, entries []logEntry) error {
	if len(entries) == 0 {
		return nil
	}

	// Build bulk insert query
	query := "INSERT INTO logs (level, message, fields, created_at) VALUES "
	values := []interface{}{}

	for i, entry := range entries {
		if i > 0 {
			query += ", "
		}

		paramOffset := i * 4
		query += fmt.Sprintf("($%d, $%d, $%d, $%d)",
			paramOffset+1, paramOffset+2, paramOffset+3, paramOffset+4)

		values = append(values,
			sql.NullString{String: entry.level, Valid: true},
			sql.NullString{String: entry.message, Valid: true},
			pqtype.NullRawMessage{RawMessage: entry.fields, Valid: true},
			entry.timestamp,
		)
	}

	_, err := b.db.ExecContext(ctx, query, values...)
	return err
}

func LogData(level string, msg string, fields map[string]interface{}) {
	now := time.Now().UTC().Round(time.Microsecond)

	// Log to stdout via zap, in one call rather than a child logger per field.
	zapFields := []zap.Field{
		zap.String("level", level),
		zap.Any("fields", fields),
		zap.Time("timestamp", now),
	}
	switch level {
	case "error":
		zap.L().Error(msg, zapFields...)
	case "debug":
		zap.L().Debug(msg, zapFields...)
	case "warn":
		zap.L().Warn(msg, zapFields...)
	case "fatal":
		zap.L().Fatal(msg, zapFields...)
	case "panic":
		zap.L().Panic(msg, zapFields...)
	default:
		zap.L().Info(msg, zapFields...)
	}

	// Add to batch for DB insertion
	if batcher == nil {
		fmt.Printf("[LOG_BATCHER] WARNING: batcher is nil - InitBatcher was never called, log not persisted: %s\n", msg)
		return
	}

	if fields == nil {
		fields = map[string]interface{}{"timestamp": now}
	}

	jsonFields, err := json.Marshal(fields)
	if err != nil {
		fmt.Printf("[LOG_BATCHER] WARNING: failed to marshal fields: %v\n", err)
		jsonFields = []byte("{}")
	}

	entry := logEntry{
		level:     level,
		message:   msg,
		fields:    jsonFields,
		timestamp: now,
	}
	batcher.add(entry)
}

func CreateLogger() *zap.Logger {
	encoderCfg := zap.NewProductionEncoderConfig()
	encoderCfg.TimeKey = "timestamp"
	encoderCfg.EncodeTime = zapcore.ISO8601TimeEncoder
	encoderCfg.EncodeLevel = zapcore.LowercaseLevelEncoder

	logger := zap.New(zapcore.NewCore(
		zapcore.NewJSONEncoder(encoderCfg),
		zapcore.NewMultiWriteSyncer(zapcore.AddSync(os.Stdout)),
		zap.DebugLevel,
	))

	return zap.Must(logger, nil)
}
