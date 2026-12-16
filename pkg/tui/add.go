package tui

import (
	"errors"
	"fmt"
	"image"
	"slices"
	"strconv"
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
	priorityField
	typeField
	statusField
	tagsField
	dependenciesField
	createButton
	formControls
)

const createLabel = " Create task "

type formChoice struct {
	options  []string
	selected int
}

func (c *formChoice) value() string { return c.options[c.selected] }

func (c *formChoice) step(delta int) {
	n := len(c.options)
	c.selected = (c.selected + n + delta) % n
}

func (c *formChoice) view() string { return "‹ " + c.value() + " ›" }

type formField struct {
	label  string
	bounds image.Rectangle
	input  *textinput.Model
	choice *formChoice
}

type taskForm struct {
	fields      [formControls]formField
	description textarea.Model
	focused     int
	inset, rows int
	height, top int
	saving      bool
	err         error
}

func newTaskForm(width, height int) *taskForm {
	input := func(placeholder string) *textinput.Model {
		field := textinput.New()
		field.Prompt = ""
		field.Placeholder = placeholder
		field.PlaceholderStyle = lipgloss.NewStyle().Foreground(muted)
		return &field
	}
	choice := func(options []string, initial string) *formChoice {
		return &formChoice{options: options, selected: slices.Index(options, initial)}
	}

	description := textarea.New()
	description.Prompt = ""
	description.ShowLineNumbers = false
	description.Placeholder = "Markdown supported"
	description.CharLimit = 0
	style := textarea.Style{Placeholder: lipgloss.NewStyle().Foreground(muted)}
	description.FocusedStyle, description.BlurredStyle = style, style

	f := &taskForm{
		description: description,
		fields: [formControls]formField{
			titleField:        {label: "Title (required)", input: input("What needs to be done?")},
			descriptionField:  {label: "Description"},
			priorityField:     {label: "Priority", choice: choice([]string{"P0", "P1", "P2", "P3", "P4", "P5", "P6", "P7", "P8", "P9"}, "P2")},
			typeField:         {label: "Type", choice: choice(meads.ValidTypes, "task")},
			statusField:       {label: "Status", choice: choice(meads.ValidStatuses, "open")},
			tagsField:         {label: "Tags", input: input("Comma-separated, e.g. api, web-ui")},
			dependenciesField: {label: "Depends on", input: input("Task IDs, e.g. #12, #34")},
		},
	}
	f.resize(width, height)
	return f
}

func (f *taskForm) resize(width, height int) {
	f.inset = min(2, max(0, (width-1)/2))
	width = max(1, min(64, width-2*f.inset))
	f.rows = max(0, height-2)

	groups := [][]int{{titleField}, {descriptionField}, {priorityField, typeField, statusField}, {tagsField}, {dependenciesField}, {createButton}}
	if width < 46 {
		groups = [][]int{{titleField}, {descriptionField}, {priorityField}, {typeField}, {statusField}, {tagsField}, {dependenciesField}, {createButton}}
	}
	f.description.SetWidth(width)
	f.description.SetHeight(max(2, min(8, f.rows-3*(len(groups)-1)-1)))
	y := 1
	for _, group := range groups {
		h := 2
		switch group[0] {
		case descriptionField:
			h = 1 + f.description.Height()
		case createButton:
			h = 1
		}
		const gap = 2
		available := width - gap*(len(group)-1)
		for i, control := range group {
			left := available*i/len(group) + gap*i
			right := available*(i+1)/len(group) + gap*i
			field := &f.fields[control]
			field.bounds = image.Rect(left, y, right, y+h)
			if field.input != nil {
				field.input.Width = max(1, field.bounds.Dx()-1)
			}
		}
		y += h + 1
	}
	f.height = y - 1
	f.revealFocus()
}

func (f *taskForm) scrollTo(row int) {
	f.top = min(max(0, row), max(0, f.height-f.rows))
}

func (f *taskForm) revealFocus() {
	bounds := f.fields[f.focused].bounds
	top := min(f.top, bounds.Min.Y)
	if bounds.Max.Y > top+f.rows {
		top = min(bounds.Min.Y, bounds.Max.Y-f.rows)
	}
	f.scrollTo(top)
}

func (f *taskForm) focus(control int) tea.Cmd {
	if input := f.fields[f.focused].input; input != nil {
		input.Blur()
	}
	f.description.Blur()
	f.focused = control
	f.revealFocus()
	if control == descriptionField {
		return f.description.Focus()
	}
	if input := f.fields[control].input; input != nil {
		return input.Focus()
	}
	return nil
}

func (f *taskForm) reject(control int, err error) tea.Cmd {
	f.err = err
	return f.focus(control)
}

func (f *taskForm) submit(store taskAdder) tea.Cmd {
	title := strings.TrimSpace(clean(f.fields[titleField].input.Value()))
	if title == "" {
		return f.reject(titleField, errors.New("Enter a task title."))
	}
	tags, err := meads.NormalizeTags(f.fields[tagsField].input.Value())
	if err != nil {
		return f.reject(tagsField, err)
	}
	task := meads.Task{Title: title, Description: clean(f.description.Value())}
	task.SetPriority(f.fields[priorityField].choice.value())
	task.SetType(f.fields[typeField].choice.value())
	task.SetStatus(f.fields[statusField].choice.value())
	task.SetTags(tags)
	dependencies := strings.TrimSpace(f.fields[dependenciesField].input.Value())
	if dependencies != "" {
		for _, raw := range strings.Split(dependencies, ",") {
			raw = strings.TrimSpace(raw)
			id, err := strconv.Atoi(strings.TrimPrefix(raw, "#"))
			if err != nil || id < 1 {
				return f.reject(dependenciesField, fmt.Errorf("Invalid dependency ID %q. Use comma-separated task IDs.", raw))
			}
			task.AddDep(id)
		}
	}
	f.saving, f.err = true, nil
	return func() tea.Msg {
		id, err := store.Add(task)
		return taskAddedMsg{id: id, err: err}
	}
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
			switch f.focused {
			case createButton:
				return f.submit(store)
			case descriptionField:
				// Let the editor insert a newline.
			default:
				return f.focus(f.focused + 1)
			}
		case "left", "right":
			if choice := f.fields[f.focused].choice; choice != nil {
				delta := 1
				if msg.Type == tea.KeyLeft {
					delta = -1
				}
				choice.step(delta)
				f.revealFocus()
				return nil
			}
		}
	case tea.MouseMsg:
		return f.mouse(msg, store)
	}
	var cmd tea.Cmd
	if f.focused == descriptionField {
		f.description, cmd = f.description.Update(msg)
	} else if input := f.fields[f.focused].input; input != nil {
		*input, cmd = input.Update(msg)
	}
	if _, ok := msg.(tea.KeyMsg); ok {
		f.revealFocus()
	}
	return cmd
}

func (f *taskForm) mouse(msg tea.MouseMsg, store taskAdder) tea.Cmd {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		f.scrollTo(f.top - 3)
	case tea.MouseButtonWheelDown:
		f.scrollTo(f.top + 3)
	case tea.MouseButtonLeft:
		if msg.Action != tea.MouseActionPress || msg.Y < 1 || msg.Y > f.rows {
			return nil
		}
		p := image.Pt(msg.X-f.inset, msg.Y-1+f.top)
		for control, field := range f.fields {
			if !p.In(field.bounds) {
				continue
			}
			x := p.X - field.bounds.Min.X
			if control == createButton {
				if x < len(createLabel) {
					return f.submit(store)
				}
				return nil
			}
			if field.choice != nil && p.Y == field.bounds.Min.Y+1 {
				switch x {
				case 0:
					field.choice.step(-1)
				case lipgloss.Width(field.choice.view()) - 1:
					field.choice.step(1)
				}
			}
			return f.focus(control)
		}
	}
	return nil
}

func (f *taskForm) view() []string {
	lines := make([]string, f.height)
	for control, field := range f.fields {
		for i, line := range f.renderField(control, field) {
			row := &lines[field.bounds.Min.Y+i]
			*row += strings.Repeat(" ", field.bounds.Min.X-lipgloss.Width(*row)) + line
		}
	}
	lines = lines[f.top:min(f.height, f.top+f.rows)]
	inset := strings.Repeat(" ", f.inset)
	for i, line := range lines {
		lines[i] = inset + line
	}
	footer := " Tab next · Ctrl+S create · Esc back"
	if f.fields[f.focused].choice != nil {
		footer = " ←/→ change ·" + footer
	}
	if f.err != nil {
		footer = lipgloss.NewStyle().Foreground(warning).Render(" " + oneLine(f.err.Error()))
	}
	return append(lines, footer)
}

func (f *taskForm) renderField(control int, field formField) []string {
	width := field.bounds.Dx()
	if control == createButton {
		button := lipgloss.NewStyle().Bold(true).Foreground(purple).Background(card)
		if f.focused == control {
			button = purpleButton
		}
		text := createLabel
		if f.saving {
			text = " Creating… "
		}
		return []string{button.Render(ansi.Truncate(text, width, ""))}
	}
	color := muted
	if control == f.focused {
		color = accent
	}
	label := lipgloss.NewStyle().Bold(true).Foreground(color).Render(ansi.Truncate(field.label, width, ""))
	canvas := lipgloss.NewStyle().Foreground(foreground).Background(card)
	var values []string
	switch {
	case field.input != nil:
		values = []string{field.input.View()}
	case field.choice != nil:
		values = []string{field.choice.view()}
	default:
		values = strings.Split(f.description.View(), "\n")
	}
	lines := []string{label}
	for _, value := range values {
		text := ansi.Truncate(value, width, "")
		lines = append(lines, canvas.Width(width).Render(restoreColors(canvas, text)))
	}
	return lines
}
