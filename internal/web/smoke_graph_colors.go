package web

import "fmt"

type smokeGraphColors struct {
	Text, Border, Background string
	Borderless, Transparent  bool
}

// ConfigureSmokeGraphColors sets native graph text, frame and background colors.
func (d *Dashboard) ConfigureSmokeGraphColors(text, border, background *[3]byte, borderless bool) {
	color := func(value *[3]byte) string {
		if value == nil {
			return ""
		}
		return fmt.Sprintf("#%02x%02x%02x", value[0], value[1], value[2])
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.smokeGraphColors = smokeGraphColors{Text: color(text), Border: color(border), Background: color(background),
		Borderless: borderless, Transparent: borderless && text == nil && border == nil && background == nil}
}
