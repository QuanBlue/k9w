package config

import (
	"fmt"
	"strconv"
	"strings"
)

// ValidateTerminalMaxSessions checks --terminal-max-sessions. Zero is a
// configuration built without a value (tests, older callers): the default.
func ValidateTerminalMaxSessions(n int) error {
	if n != 0 && (n < MinTerminalMaxSessions || n > MaxTerminalMaxSessions) {
		return fmt.Errorf("--terminal-max-sessions must be between %d and %d", MinTerminalMaxSessions, MaxTerminalMaxSessions)
	}
	return nil
}

// ValidateTerminalFileMaxBytes checks --terminal-file-max-bytes; zero is the default.
func ValidateTerminalFileMaxBytes(n int64) error {
	if n != 0 && (n < MinTerminalFileMaxBytes || n > MaxTerminalFileMaxBytes) {
		return fmt.Errorf("--terminal-file-max-bytes must be between %d (1 MiB) and %d (100 MiB)", MinTerminalFileMaxBytes, MaxTerminalFileMaxBytes)
	}
	return nil
}

// ParseTerminalMaxSessions reads and checks a terminal-max-sessions value.
func ParseTerminalMaxSessions(v string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n == 0 {
		return 0, fmt.Errorf("--terminal-max-sessions must be a whole number between %d and %d", MinTerminalMaxSessions, MaxTerminalMaxSessions)
	}
	return n, ValidateTerminalMaxSessions(n)
}

// ParseTerminalFileMaxBytes reads and checks a terminal-file-max-bytes value.
func ParseTerminalFileMaxBytes(v string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("--terminal-file-max-bytes must be a whole number of bytes between %d (1 MiB) and %d (100 MiB)", MinTerminalFileMaxBytes, MaxTerminalFileMaxBytes)
	}
	return n, ValidateTerminalFileMaxBytes(n)
}

// TerminalSessions is the effective per-user terminal cap (the default for zero).
func (c *Config) TerminalSessions() int {
	if c == nil || c.TerminalMaxSessions <= 0 {
		return DefaultTerminalMaxSessions
	}
	return c.TerminalMaxSessions
}

// TerminalFileMax is the effective file transfer cap (the default for zero).
func (c *Config) TerminalFileMax() int64 {
	if c == nil || c.TerminalFileMaxBytes <= 0 {
		return DefaultTerminalFileMaxBytes
	}
	return c.TerminalFileMaxBytes
}
