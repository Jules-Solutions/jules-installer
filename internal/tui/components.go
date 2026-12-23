// Package tui — components.go defines reusable TUI components.
package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// spinnerFrames is the sequence of characters used for the animated spinner.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// SpinnerWithMessage renders an animated spinner followed by a message.
// frame should be incremented by the caller each tick (wraps automatically).
func SpinnerWithMessage(frame int, message string) string {
	f := spinnerFrames[frame%len(spinnerFrames)]
	return titleStyle.Render(f) + " " + bodyStyle.Render(message)
}

// StatusLine renders a single status line with a leading icon.
//
// status must be one of: "pass", "fail", "warn", "skip", "pending".
func StatusLine(status, label, detail string) string {
	var icon string

	switch status {
	case "pass":
		icon = successStyle.Render("✓")
	case "fail":
		icon = errorStyle.Render("✗")
	case "warn":
		icon = warningStyle.Render("!")
	case "skip":
		icon = mutedStyle.Render("–")
	default: // pending / unknown
		icon = mutedStyle.Render("⟳")
	}

	line := icon + " " + bodyStyle.Render(label)
	if detail != "" {
		line += " " + mutedStyle.Render("("+detail+")")
	}
	return line
}

// ChecklistItem renders a single checklist entry with a checkbox.
func ChecklistItem(checked bool, label string) string {
	if checked {
		return successStyle.Render("[✓]") + " " + bodyStyle.Render(label)
	}
	return mutedStyle.Render("[ ]") + " " + bodyStyle.Render(label)
}

// KeyValueRow renders a label: value pair aligned for display.
func KeyValueRow(key, value string) string {
	return mutedStyle.Render(fmt.Sprintf("%-18s", key+":")) + " " + highlightStyle.Render(value)
}

// wrapped renders text behind a mark, broken at the window's width: Bubbletea cuts what is wider off. Of a text longer
// than maxLines the middle goes, because the first lines say what failed and the last ones why and what to do.
func wrapped(mark, text string, style lipgloss.Style, width, maxLines int) string {
	if width <= 0 {
		width = 80
	}
	indent := strings.Repeat(" ", lipgloss.Width(mark)+1)
	lines := strings.Split(lipgloss.NewStyle().Width(max(width-len(indent)-1, 20)).Render(text), "\n")
	if n := len(lines); n > maxLines {
		head := max(1, maxLines/3)
		lines = append(append(lines[:head:head], "…"), lines[n-(maxLines-head-1):]...)
	}
	for i, l := range lines {
		lines[i] = style.Render(strings.TrimRight(l, " "))
	}
	return mark + " " + strings.Join(lines, "\n"+indent) + "\n"
}

// fit breaks the lines of a screen that are wider than the window, with their indent: Bubbletea cuts them off.
func fit(view string, width int) string {
	if width <= 0 {
		return view
	}
	lines := strings.Split(view, "\n")
	for i, l := range lines {
		if lipgloss.Width(l) <= width {
			continue
		}
		text := strings.TrimLeft(l, " ")
		indent := l[:len(l)-len(text)]
		if len(indent) > width/2 {
			indent = ""
		}
		broken := strings.Split(lipgloss.NewStyle().Width(width-len(indent)).Render(text), "\n")
		for j := range broken {
			broken[j] = indent + strings.TrimRight(broken[j], " ")
		}
		lines[i] = strings.Join(broken, "\n")
	}
	return strings.Join(lines, "\n")
}

// HRule returns a horizontal divider line of the given width.
func HRule(width int) string {
	return mutedStyle.Render(strings.Repeat("─", max(width, 0)))
}

// Paragraph wraps text at width and returns it styled as body text.
func Paragraph(text string) string {
	return bodyStyle.Render(text)
}
