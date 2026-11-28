package logging

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/natefinch/lumberjack.v2"
)

type LogEvent struct {
	Timestamp  time.Time
	Tenant     string
	Level      string
	Caller     string
	LoggerName string
	Key        string
	Message    string
	RawBytes   []byte
}

// logging/asyncwriter.go

type asyncAppender struct {
	ch            chan LogEvent
	fileAppenders map[string]*lumberjack.Logger // Map of tenant mnemonic -> lumberjack instance
	fileMu        sync.RWMutex
	fileCfg       FileConfig // Rotation settings template
	dbwriter      *sql.DB
	dbDriverName  string
	dbdml         string
	dbstmt        *sql.Stmt
	wg            sync.WaitGroup
}

// logging/asyncwriter.go

func (a *asyncAppender) getOrCreateFileAppender(tenant string) *lumberjack.Logger {
	if tenant == "" {
		tenant = os.Getenv("VAPP_SYSID")
	}

	a.fileMu.RLock()
	appender, exists := a.fileAppenders[tenant]
	a.fileMu.RUnlock()
	if exists {
		return appender
	}

	a.fileMu.Lock()
	defer a.fileMu.Unlock()

	// Double-check after acquiring write lock
	if app, exists := a.fileAppenders[tenant]; exists {
		return app
	}

	logPath := filepath.Join(a.fileCfg.Directory, fmt.Sprintf("%s-vapp.log", strings.ToLower(tenant)))
	absPath, err := filepath.Abs(logPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to resolve log path for tenant %s: %v\n", tenant, err)
		return nil
	}
	log.Printf("Log file is %s\n", absPath)
	appender = &lumberjack.Logger{
		Filename:   absPath,
		MaxSize:    a.fileCfg.MaxSizeMB,
		MaxBackups: a.fileCfg.MaxBackups,
		MaxAge:     a.fileCfg.MaxAgeDays,
		Compress:   a.fileCfg.Compress,
	}

	if a.fileAppenders == nil {
		a.fileAppenders = make(map[string]*lumberjack.Logger)
	}
	a.fileAppenders[tenant] = appender
	return appender
}

func newAsyncAppender(bufferSize int, _ *lumberjack.Logger, dbwriter *sql.DB, dbDriverName string, dbdml string) *asyncAppender {
	a := &asyncAppender{
		ch: make(chan LogEvent, bufferSize), // e.g., bufferSize = 8192
		// fileappender: fileAppender,
		fileAppenders: make(map[string]*lumberjack.Logger, 0),
		dbwriter:      dbwriter,
		dbDriverName:  dbDriverName,
		dbdml:         dbdml,
	}

	a.wg.Add(1)
	go a.startWorker()

	return a
}

// Non-blocking produce operation
func (a *asyncAppender) submit(event LogEvent) {
	select {
	case a.ch <- event:
		// Message enqueued successfully
	default:
		// Queue full! Drop log or print emergency warning to prevent application lockup
	}
}

func (a *asyncAppender) startWorker() {
	defer a.wg.Done()
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "recovered panic in async log worker: %v\n", r)
		}
	}()

	for event := range a.ch {
		var ferr, dberr error
		// var fn int
		// var dbr sql.Result
		// 1. File I/O
		// Write to tenant log file with full rotation support
		if a.fileCfg.Directory != "" {
			appender := a.getOrCreateFileAppender(event.Tenant)
			if appender != nil {
				_, ferr = appender.Write(event.RawBytes)
			}
		}

		if a.dbstmt != nil {
			_, dberr = a.dbstmt.Exec(event.Timestamp, event.Tenant, event.Level, event.Caller, event.LoggerName, event.Key, event.Message)
		}
		// fmt.Println(fn, dbr)
		// fmt.Println(ferr, dberr)
		if (a.fileAppenders != nil && ferr != nil) && dberr != nil {
			os.Stderr.Write([]byte(dberr.Error()))
			os.Stderr.Write(event.RawBytes)
		}
	}
}

// Call on application shutdown to ensure all queued logs are written
func (a *asyncAppender) stop() {
	log.Printf("Stop request received on %#v", a)
	close(a.ch) // Signals worker to exit after draining channel
	a.wg.Wait()
}
