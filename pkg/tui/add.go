package tui

import (
	"errors"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/jpillora/meads/pkg/meads"
)

type taskAdder interface {
	Add(meads.Task) (int, error)
}

type taskAddedMsg struct {
	id  int
	err error
}

const (
	titleField = iota
	descriptionField
	createButton
	formControls
)

const (
	titleRow       = 2
	descriptionRow = 5
	createLabel    = " Create task "
)

type taskForm struct {
	title        textinput.Model
	description  textarea.Model
	focused      int
	inset, width int
	rows         int
	saving       bool
	err          error
}

func newTaskForm(width, height int) *taskForm {
	title := textinput.New()
	title.Prompt = ""
	title.Placeholder = "What needs to be done?"
	title.PlaceholderStyle = lipgloss.NewStyle().Foreground(muted)

	description := textarea.New()
	description.Prompt = ""
	description.ShowLineNumbers = false
	description.Placeholder = "Markdown supported"
	description.CharLimit = 0
	style := textarea.Style{Placeholder: lipgloss.NewStyle().Foreground(muted)}
	description.FocusedStyle, description.BlurredStyle = style, style

	f := &taskForm{title: title, description: description}
	f.resize(width, height)
	return f
}

func (f *taskForm) resize(width, height int) {
	f.inset = min(2, max(0, (width-1)/2))
	f.width = max(1, min(64, width-2*f.inset))
	f.rows = max(0, height-2)
	f.title.Width = max(1, f.width-1)
	f.description.SetWidth(f.width)
	f.description.SetHeight(max(1, min(8, height-10)))
}

func (f *taskForm) focus(control int) tea.Cmd {
	f.focused = control
	f.title.Blur()
	f.description.Blur()
	switch control {
	case titleField:
		return f.title.Focus()
	case descriptionField:
		return f.description.Focus()
	}
	return nil
}

func (f *taskForm) submit(store taskAdder) tea.Cmd {
	title := strings.TrimSpace(clean(f.title.Value()))
	if title == "" {
		f.err = errors.New("Enter a task title.")
		return f.focus(titleField)
	}
	task := meads.Task{Title: title, Description: clean(f.description.Value())}
	task.SetStatus("open")
	f.saving, f.err = true, nil
	return func() tea.Msg {
		id, err := store.Add(task)
		return taskAddedMsg{id: id, err: err}
	}
}

func (f *taskForm) createRow() int { return descriptionRow + f.description.Height() + 1 }

func (f *taskForm) firstRow() int {
	row := titleRow
	switch f.focused {
	case descriptionField:
		row = descriptionRow
	case createButton:
		row = f.createRow()
	}
	return max(0, row-f.rows+1)
}

func (f *taskForm) update(msg tea.Msg, store taskAdder) tea.Cmd {
	if f.saving {
		return nil
	}
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "tab":
			return f.focus((f.focused + 1) % formControls)
		case "shift+tab":
			return f.focus((f.focused + formControls - 1) % formControls)
		case "ctrl+s":
			return f.submit(store)
		case "enter":
			if f.focused == titleField {
				return f.focus(descriptionField)
			}
			if f.focused == createButton {
				return f.submit(store)
			}
		}
	case tea.MouseMsg:
		if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft || msg.Y < 1 || msg.Y > f.rows || msg.X < f.inset || msg.X >= f.inset+f.width {
			return nil
		}
		row := f.firstRow() + msg.Y - 1
		switch {
		case row == titleRow:
			return f.focus(titleField)
		case row >= descriptionRow && row < descriptionRow+f.description.Height():
			return f.focus(descriptionField)
		case row == f.createRow() && msg.X < f.inset+len(createLabel):
			return f.submit(store)
		}
		return nil
	}
	var cmd tea.Cmd
	switch f.focused {
	case titleField:
		f.title, cmd = f.title.Update(msg)
	case descriptionField:
		f.description, cmd = f.description.Update(msg)
	}
	return cmd
}

func (f *taskForm) view() []string {
	field := lipgloss.NewStyle().Foreground(foreground).Background(card)
	label := func(text string, control int) string {
		color := muted
		if f.focused == control {
			color = accent
		}
		return lipgloss.NewStyle().Bold(true).Foreground(color).Render(text)
	}
	button := lipgloss.NewStyle().Bold(true).Foreground(purple).Background(card)
	if f.focused == createButton {
		button = purpleButton
	}
	text := createLabel
	if f.saving {
		text = " Creating… "
	}
	title := ansi.Truncate(f.title.View(), f.width, "")
	lines := []string{"", label("Title (required)", titleField), field.Width(f.width).Render(restoreColors(field, title)), "", label("Description", descriptionField)}
	for _, line := range strings.Split(f.description.View(), "\n") {
		lines = append(lines, field.Width(f.width).Render(restoreColors(field, line)))
	}
	lines = append(lines, "", button.Render(text))
	start := f.firstRow()
	lines = lines[start:min(len(lines), start+f.rows)]
	for i, line := range lines {
		lines[i] = strings.Repeat(" ", f.inset) + line
	}
	footer := " Tab next · Ctrl+S create · Esc back"
	if f.err != nil {
		footer = lipgloss.NewStyle().Foreground(warning).Render(" " + oneLine(f.err.Error()))
	}
	return append(lines, footer)
}
