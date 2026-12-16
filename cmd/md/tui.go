package main

import (
	"github.com/jpillora/meads/pkg/meads"
	"github.com/jpillora/meads/pkg/tui"
)

type tuiCmd struct {
	globals *globals
}

func (c *tuiCmd) Run() error {
	store, err := c.globals.tasks()
	if err != nil {
		return err
	}
	return tui.Run(tuiTasks{Reader: store, globals: c.globals})
}

type tuiTasks struct {
	tui.Reader
	globals *globals
}

func (s tuiTasks) Add(task meads.Task) (int, error) {
	return s.globals.addTask(task)
}
