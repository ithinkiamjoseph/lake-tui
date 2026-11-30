package main

import (
	"os"
	"os/exec"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func editMarkdown(original string, closed func(content, path string, err error) tea.Msg) (tea.Cmd, error) {
	file, err := os.CreateTemp("", "lake-*.md")
	if err != nil {
		return nil, err
	}
	path := file.Name()
	_, err = file.WriteString(original)
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	editor := strings.TrimSpace(os.Getenv("EDITOR"))
	if editor == "" {
		editor = "nvim"
	}
	cmd := exec.Command("sh", "-c", `exec `+editor+` "$1"`, "lake-editor", path)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			return closed("", path, err)
		}
		data, err := os.ReadFile(path)
		return closed(string(data), path, err)
	}), nil
}
