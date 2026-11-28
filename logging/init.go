package logging

import (
	"valluvapp/core"
)

func init() {
	core.RegisterErrors(errorDefinitions)
	for _, v := range levelToString {
		shortenedLevel[v] = v[:4]
	}
	l := NewLogger()
	l.configure("logging.json")
}
