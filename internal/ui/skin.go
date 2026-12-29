package ui

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	"github.com/charmbracelet/lipgloss"
	"gopkg.in/yaml.v3"

	"agent-watch/internal/config"
)

// Skin maps k9s-like colour keys to colours: 0-255 or #rrggbb (D85).
type Skin map[string]string

// skinKeys are the base keys a skin may set, and the style each one changes; themed has the others.
var skinKeys = map[string]func(c lipgloss.Color){
	"body":               func(c lipgloss.Color) { styles[""] = styles[""].Foreground(c) },
	"frame.border":       func(c lipgloss.Color) { frameStyle = frameStyle.Foreground(c) },
	"frame.title":        func(c lipgloss.Color) { titleStyle = titleStyle.Foreground(c) },
	"frame.crumbs":       func(c lipgloss.Color) { crumbStyle = crumbStyle.Background(c) },
	"views.table.header": func(c lipgloss.Color) { headerStyle = headerStyle.Foreground(c) },
	"key":                func(c lipgloss.Color) { keyStyle = keyStyle.Foreground(c) },
	"label":              func(c lipgloss.Color) { labelStyle = labelStyle.Foreground(c) },
	"logo":               func(c lipgloss.Color) { logoStyle = logoStyle.Foreground(c) },
	"dialog":             func(c lipgloss.Color) { dialogStyle = dialogStyle.Foreground(c) },
	"flash.ok":           func(c lipgloss.Color) { flashStyle = flashStyle.Foreground(c) },
	"flash.error":        func(c lipgloss.Color) { flashErr = flashErr.Foreground(c) },
	"status.idle":        func(c lipgloss.Color) { styles["idle"] = styles["idle"].Foreground(c) },
	"status.busy":        func(c lipgloss.Color) { styles["busy"] = styles["busy"].Foreground(c) },
	"status.waiting":     func(c lipgloss.Color) { styles["waiting"] = styles["waiting"].Foreground(c) },
	"status.error":       func(c lipgloss.Color) { styles["error"] = styles["error"].Foreground(c) },
	"status.stopped":     func(c lipgloss.Color) { styles["stopped"] = styles["stopped"].Foreground(c) },
}

var hexColour = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// themed are the keys of the meters. Each names a style of its own in styles, with the
// colour of the base style given here unless the skin sets it (D221).
var themed = map[string]func() lipgloss.Style{
	"meter.low":  rowStyle("stopped"),
	"meter.mid":  rowStyle("busy"),
	"meter.high": rowStyle("waiting"),
	"meter.burn": rowStyle("error"),
}

// unused are the keys of the timeline that was under :agents until D237. A skin that has them still loads.
var unused = map[string]bool{
	"timeline.new": true, "timeline.assigned": true, "timeline.progress": true, "timeline.review": true,
	"timeline.failed": true, "timeline.done": true, "timeline.waiting": true,
	"slice.done": true, "slice.pending": true, "slice.active": true,
	"loop.build": true, "loop.verify": true, "loop.deliver": true,
}

func rowStyle(name string) func() lipgloss.Style {
	return func() lipgloss.Style { return styles[name] }
}

func init() { buildThemed(Skin{}) }

// buildThemed makes the themed styles, from s or else from the base styles as they are now.
func buildThemed(s Skin) {
	for k, base := range themed {
		c := base().GetForeground()
		if v, ok := s[k]; ok {
			c = lipgloss.Color(v)
		}
		styles[k] = lipgloss.NewStyle().Foreground(c)
	}
}

// themes are the built-in skins, by the names in config.Themes: [ui] theme chooses one, or a skin file
// with "extends" (D221, D260). They leave the themed keys out, so that those follow a base colour the
// file changes.
var themes = map[string]Skin{
	"dark": {}, // the defaults in style.go
	// Every colour is at 7:1 or better on black.
	"high-contrast": {
		"body": "#ffffff", "frame.border": "#5fafff", "frame.title": "#ffffff", "frame.crumbs": "#ffff00",
		"views.table.header": "#ffffff", "key": "#00ffff", "label": "#ffaf5f", "logo": "#ffaf5f", "dialog": "#ffff00",
		"flash.ok": "#00ffff", "flash.error": "#ff8787",
		"status.idle": "#00ffff", "status.busy": "#00ff00", "status.waiting": "#ffff00", "status.error": "#ff8787", "status.stopped": "#c0c0c0",
	},
	// For a light background, which aw doesn't paint. Every text is at 4.5:1 or better on white, and
	// each colour is one of the 256 palette's, so it is the same there. On 16 colours they become red,
	// green, magenta, blue and grey: never yellow or cyan, which many terminals draw too pale for white.
	// frame.crumbs is a background, under black.
	"light": {
		"body": "#000000", "frame.border": "#005faf", "frame.title": "#005f87", "frame.crumbs": "#ff8700",
		"views.table.header": "#000000", "key": "#005faf", "label": "#af5f00", "logo": "#af5f00", "dialog": "#8700af",
		"flash.ok": "#005f87", "flash.error": "#af0000",
		"status.idle": "#005f87", "status.busy": "#008700", "status.waiting": "#8700af", "status.error": "#af0000", "status.stopped": "#5f5f5f",
	},
}

func checkColour(k, v string) error {
	if skinKeys[k] == nil && themed[k] == nil && !unused[k] {
		return fmt.Errorf("unknown skin key %q", k)
	}
	if n, err := strconv.Atoi(v); (err != nil || n < 0 || n > 255) && !hexColour.MatchString(v) {
		return fmt.Errorf("%s: colour %q must be 0-255 or #rrggbb", k, v)
	}
	return nil
}

// ParseSkin reads a skin file, refusing unknown keys and colours that aren't 0-255 or #rrggbb. The
// result is the theme that "extends" names, else the given one, with the file's own keys over it.
func ParseSkin(raw []byte, theme string) (Skin, error) {
	own := map[string]string{}
	if err := yaml.Unmarshal(raw, &own); err != nil {
		return nil, err
	}
	if name, ok := own["extends"]; ok {
		if !slices.Contains(config.Themes, name) {
			return nil, fmt.Errorf("extends: unknown theme %q (want %s)", name, config.ThemeNames())
		}
		theme = name
		delete(own, "extends")
	}
	s := Skin{}
	maps.Copy(s, themes[theme])
	for _, k := range slices.Sorted(maps.Keys(own)) {
		if err := checkColour(k, own[k]); err != nil {
			return nil, err
		}
		s[k] = own[k]
	}
	return s, nil
}

// LoadSkin reads <projectHome>/skin.yaml, else <userConfig>/aw/skin.yaml; its keys go
// over the theme (D260). With neither it is the theme alone, which for dark is empty (the defaults).
func LoadSkin(projectHome, userConfig, theme string) (Skin, error) {
	paths := []string{filepath.Join(projectHome, "skin.yaml")}
	if userConfig != "" {
		paths = append(paths, filepath.Join(userConfig, "aw", "skin.yaml"))
	}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s, err := ParseSkin(raw, theme)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		return s, nil
	}
	return ParseSkin(nil, theme)
}

// ApplySkin sets the TUI's styles from s and returns a function that puts them back.
func ApplySkin(s Skin) func() {
	saved := map[string]lipgloss.Style{}
	for k, v := range styles {
		saved[k] = v
	}
	frame, title, crumb, header, key, label, logo, dialog, ok, bad :=
		frameStyle, titleStyle, crumbStyle, headerStyle, keyStyle, labelStyle, logoStyle, dialogStyle, flashStyle, flashErr
	for k, v := range s {
		if f := skinKeys[k]; f != nil {
			f(lipgloss.Color(v))
		}
	}
	buildThemed(s)
	return func() {
		styles = saved
		frameStyle, titleStyle, crumbStyle, headerStyle, keyStyle, labelStyle, logoStyle, dialogStyle, flashStyle, flashErr =
			frame, title, crumb, header, key, label, logo, dialog, ok, bad
	}
}

// ValidView reports whether name is a view command (for [ui] default_view).
func ValidView(name string) bool {
	if name == "quit" || name == "terminal" {
		return false
	}
	for _, c := range commands {
		if c == name {
			return true
		}
	}
	return false
}

// Current is the title of the view on top (for tests and the CLI).
func (a *App) Current() string { return a.top().title() }
