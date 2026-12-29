package ui

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const (
	colorReset  = "\033[0m"
	colorRed    = "\033[31m"
	colorGreen  = "\033[32m"
	colorYellow = "\033[33m"
	colorBlue   = "\033[34m"
	colorCyan   = "\033[36m"
	colorGray   = "\033[90m"
	colorBold   = "\033[1m"
)

// Options controls global UI behavior.
type Options struct {
	Yes     bool
	DryRun  bool
	Verbose bool
	NoColor bool
	In      io.Reader
	Out     io.Writer
	ErrOut  io.Writer
}

var Global = &Options{
	In:     os.Stdin,
	Out:    os.Stdout,
	ErrOut: os.Stderr,
}

func useColor() bool {
	if Global.NoColor || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	return true
}

func paint(code, s string) string {
	if !useColor() {
		return s
	}
	return code + s + colorReset
}

func Info(format string, args ...any) {
	fmt.Fprintf(Global.Out, "%s %s\n", paint(colorBlue, "[INFO]"), fmt.Sprintf(format, args...))
}

func Success(format string, args ...any) {
	fmt.Fprintf(Global.Out, "%s %s\n", paint(colorGreen, "[OK]  "), fmt.Sprintf(format, args...))
}

func Warn(format string, args ...any) {
	fmt.Fprintf(Global.ErrOut, "%s %s\n", paint(colorYellow, "[WARN]"), fmt.Sprintf(format, args...))
}

func Error(format string, args ...any) {
	fmt.Fprintf(Global.ErrOut, "%s %s\n", paint(colorRed, "[ERR] "), fmt.Sprintf(format, args...))
}

func Step(format string, args ...any) {
	fmt.Fprintf(Global.Out, "%s %s\n", paint(colorCyan+colorBold, "==>"), paint(colorBold, fmt.Sprintf(format, args...)))
}

func DryRunLog(format string, args ...any) {
	fmt.Fprintf(Global.Out, "%s %s\n", paint(colorGray, "[DRY] "), fmt.Sprintf(format, args...))
}

func Debug(format string, args ...any) {
	if Global.Verbose {
		fmt.Fprintf(Global.Out, "%s %s\n", paint(colorGray, "[DBG] "), fmt.Sprintf(format, args...))
	}
}

// Confirm prompts the user for yes/no confirmation.
func Confirm(prompt string, defaultYes bool) bool {
	if Global.Yes {
		return true
	}
	suffix := "[y/N]"
	if defaultYes {
		suffix = "[Y/n]"
	}
	fmt.Fprintf(Global.Out, "%s %s %s: ", paint(colorCyan, "[?]"), prompt, suffix)
	reader := bufio.NewReader(Global.In)
	line, err := reader.ReadString('\n')
	if err != nil {
		return defaultYes
	}
	line = strings.TrimSpace(strings.ToLower(line))
	if line == "" {
		return defaultYes
	}
	return line == "y" || line == "yes"
}

// Input prompts the user for a single line string with a default value.
func Input(prompt, defaultVal string) string {
	if Global.Yes {
		return defaultVal
	}
	if defaultVal != "" {
		fmt.Fprintf(Global.Out, "%s %s [%s]: ", paint(colorCyan, "[?]"), prompt, defaultVal)
	} else {
		fmt.Fprintf(Global.Out, "%s %s: ", paint(colorCyan, "[?]"), prompt)
	}
	reader := bufio.NewReader(Global.In)
	line, err := reader.ReadString('\n')
	if err != nil {
		return defaultVal
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return defaultVal
	}
	return line
}

// Select asks the user to choose one option from a list.
func Select(prompt string, options []string, defaultIdx int) int {
	if len(options) == 0 {
		return -1
	}
	if defaultIdx < 0 || defaultIdx >= len(options) {
		defaultIdx = 0
	}
	if Global.Yes || len(options) == 1 {
		return defaultIdx
	}

	fmt.Fprintf(Global.Out, "%s %s\n", paint(colorCyan, "[?]"), prompt)
	for i, opt := range options {
		marker := " "
		if i == defaultIdx {
			marker = "*"
		}
		fmt.Fprintf(Global.Out, "  %s %d) %s\n", paint(colorGreen, marker), i+1, opt)
	}
	fmt.Fprintf(Global.Out, "Select [1-%d] (default %d): ", len(options), defaultIdx+1)
	reader := bufio.NewReader(Global.In)
	line, err := reader.ReadString('\n')
	if err != nil {
		return defaultIdx
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return defaultIdx
	}
	idx, err := strconv.Atoi(line)
	if err != nil || idx < 1 || idx > len(options) {
		Warn("Invalid selection %q, using default (%d)", line, defaultIdx+1)
		return defaultIdx
	}
	return idx - 1
}

// PrintTable prints an aligned ASCII table.
func PrintTable(headers []string, rows [][]string) {
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = len(h)
	}
	for _, row := range rows {
		for i := 0; i < len(headers) && i < len(row); i++ {
			if len(row[i]) > widths[i] {
				widths[i] = len(row[i])
			}
		}
	}

	printRow := func(cols []string, bold bool) {
		var parts []string
		for i := range headers {
			val := ""
			if i < len(cols) {
				val = cols[i]
			}
			padded := val + strings.Repeat(" ", widths[i]-len(val))
			if bold {
				padded = paint(colorBold, padded)
			}
			parts = append(parts, padded)
		}
		fmt.Fprintln(Global.Out, strings.Join(parts, "  "))
	}

	printRow(headers, true)
	sep := make([]string, len(headers))
	for i, w := range widths {
		sep[i] = strings.Repeat("-", w)
	}
	printRow(sep, false)
	for _, r := range rows {
		printRow(r, false)
	}
}
