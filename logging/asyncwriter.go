package logging

import (
	"time"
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
