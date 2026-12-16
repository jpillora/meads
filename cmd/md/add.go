package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/jpillora/meads/pkg/meads"
)

type addCmd struct {
	globals         *globals
	Args            []string `opts:"mode=arg,min=0" help:"Note: inline task descriptions are JSON-encoded markdown — '\\n', '\\t', '\\uXXXX', etc. all decode. Use --description-file=- with a quoted HEREDOC for literal multiline Markdown.\n\nTwo modes for setting task fields:\n\n(1) Free-form string. Pass a single argument and meads extracts:\n      type prefix:   bug: / task: / feature: / idea:   (optional)\n      priority:      P0-P9 anywhere in the string      (default P2)\n      title:         text before the first '. ' (period+space) or newline\n      description:   text after that split point\n    Examples:\n      md add 'Fix the login bug'\n      md add 'bug: Fix login P1. Session cookie expires after 5min'\n      md add 'Fix login.\\nSession cookie expires.\\n\\nSteps to repro...'\n\n(2) Explicit flags. Set each field via --title, --type, --priority, etc.\n    Example:\n      md add --type=bug --priority=P1 --title='Fix login' \\\n             --description='## Steps\\n1. Repro\\n2. Patch'"`
	Title           string   `help:"Set task title"`
	Status          string   `help:"Set task status (draft, open, inprogress, blocked, closed)"`
	Priority        string   `help:"Set task priority (P0-P9 or 0-9)"`
	Type            string   `help:"Set task type (bug, task, feature, idea)"`
	DependsOn       string   `opts:"name=depends-on" help:"Set dependency task ID"`
	Tags            string   `help:"Set task tags — comma-separated, each lowercase letters, numbers and dashes (e.g. api,backend)"`
	Description     string   `help:"Set task description inline — markdown with JSON-style escapes (\\n, \\t, \\uXXXX, etc.)"`
	DescriptionFile string   `opts:"name=description-file" help:"Path to a markdown file to use as the task description; use - to read stdin (for example, a quoted HEREDOC). Content is taken literally, with trailing blank lines trimmed"`
	Draft           bool     `help:"Create task with draft status (defaults to open)"`
}

type createCmd struct {
	addCmd
}

var (
	typeRe     = regexp.MustCompile(`^(bug|task|feature|idea):`)
	priorityRe = regexp.MustCompile(`\bP(\d)\b`)
)

// decodeJSONEscapes processes JSON-style escape sequences (\n, \t, \\, \", \uXXXX,
// etc.) so multi-line markdown fits in a single shell argument. Unrecognised
// escapes and unescaped bytes pass through unchanged.
func decodeJSONEscapes(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for len(s) > 0 {
		if s[0] != '\\' {
			b.WriteByte(s[0])
			s = s[1:]
			continue
		}
		r, _, rest, err := strconv.UnquoteChar(s, 0)
		if err != nil {
			b.WriteByte(s[0])
			s = s[1:]
			continue
		}
		b.WriteRune(r)
		s = rest
	}
	return b.String()
}

func (c *addCmd) Run() error {
	g, args := c.globals, c.Args
	title, status, priority, typ := c.Title, c.Status, c.Priority, c.Type
	// Inline descriptions are JSON-encoded markdown. File and stdin content
	// is already real Markdown and must remain literal.
	description := decodeJSONEscapes(c.Description)
	// --description and --description-file are mutually exclusive
	if description != "" && c.DescriptionFile != "" {
		return fmt.Errorf("cannot use both --description and --description-file")
	}
	// Read description from file if provided
	if c.DescriptionFile != "" {
		var err error
		description, err = readDescriptionFile(c.DescriptionFile, g.stdinReader())
		if err != nil {
			return err
		}
	}
	// Parse args if provided
	if len(args) > 0 {
		input := strings.Join(args, " ")
		input = decodeJSONEscapes(input)
		// (1) Extract type prefix
		var parsedType string
		if m := typeRe.FindStringSubmatch(input); m != nil {
			parsedType = m[1]
			input = strings.TrimLeft(input[len(m[0]):], " ")
		}
		// (2) Extract priority
		var parsedPriority string
		if m := priorityRe.FindStringSubmatch(input); m != nil {
			parsedPriority = m[0] // full "P\d" match
			input = strings.TrimSpace(priorityRe.ReplaceAllString(input, ""))
		}
		// (3) Split title/description at the first ". " (period+space) or newline.
		parsedTitle, parsedDescription := meads.SplitTitleDescription(input)
		// Check for conflicts between flags and parsed values
		if typ != "" && parsedType != "" {
			return fmt.Errorf("type set by both flag and argument")
		}
		if priority != "" && parsedPriority != "" {
			return fmt.Errorf("priority set by both flag and argument")
		}
		if title != "" && parsedTitle != "" {
			return fmt.Errorf("title set by both flag and argument")
		}
		if description != "" && parsedDescription != "" {
			return fmt.Errorf("description set by both flag and argument")
		}
		// Apply parsed values
		if parsedType != "" {
			typ = parsedType
		}
		if parsedPriority != "" {
			priority = parsedPriority
		}
		if parsedTitle != "" {
			title = parsedTitle
		}
		if parsedDescription != "" {
			description = parsedDescription
		}
	}
	if title == "" {
		return fmt.Errorf("title is required")
	}
	// Default status
	if c.Draft {
		if status != "" {
			return fmt.Errorf("cannot use --draft with --status")
		}
		status = "draft"
	}
	if status == "" {
		status = "open"
	}
	if err := meads.ValidateStatus(status); err != nil {
		return err
	}
	if typ != "" {
		if err := meads.ValidateType(typ); err != nil {
			return err
		}
	}
	t := meads.Task{}
	t.Title = title
	t.SetStatus(status)
	if priority != "" {
		p, err := meads.NormalizePriority(priority)
		if err != nil {
			return err
		}
		t.SetPriority(p)
	}
	if c.DependsOn != "" {
		n, err := strconv.Atoi(c.DependsOn)
		if err != nil {
			return fmt.Errorf("invalid depends-on: %s", c.DependsOn)
		}
		t.SetDependsOn([]int{n})
	}
	if typ != "" {
		t.SetType(typ)
	}
	if c.Tags != "" {
		tags, err := meads.NormalizeTags(c.Tags)
		if err != nil {
			return err
		}
		t.SetTags(tags)
	}
	if description != "" {
		t.Description = description
	}
	id, err := g.addTask(t)
	if err != nil {
		return err
	}
	fmt.Printf("added task %d\n", id)
	return nil
}

func (g *globals) addTask(t meads.Task) (int, error) {
	ts, err := g.tasks()
	if err != nil {
		return 0, err
	}
	id, err := ts.Add(t)
	if err != nil {
		return 0, err
	}
	t.ID = id
	postWebhook(g, "add", t)
	scheduleSync(g)
	return id, nil
}
