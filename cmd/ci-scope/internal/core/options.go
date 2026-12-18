// Shared command-line state of ci-scope: its parsed options and process context.
package core

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

type Options struct {
	Command, Root, Repository, Head string
	JSON, RestartAgent              bool
	Timeout                         float64
	WaitStarted                     time.Time
}

type Credential struct{ Header, Token string }

func HomeDir() string { h, _ := os.UserHomeDir(); return filepath.Clean(h) }

var CommandContext = context.Background()
