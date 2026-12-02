package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

func login(c *client) error {
	fmt.Fprint(os.Stderr, "Email: ")
	email, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	email = strings.TrimSpace(email)
	if email == "" {
		return errors.New("email is required")
	}
	fmt.Fprint(os.Stderr, "Password: ")
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return fmt.Errorf("read password from terminal: %w", err)
	}
	if len(password) == 0 {
		return errors.New("password is required")
	}
	if _, err := c.authenticate("password", map[string]string{"email": email, "password": string(password)}, ""); err != nil {
		return err
	}
	fmt.Println("Signed in.")
	return nil
}

func run(args []string) error {
	const usage = "Usage: lake [login|tasks|notes|people|calendar|ask|stream|health|bible] [reference]\nRun lake on its own for the home screen."
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Println(usage)
		return nil
	}
	command := "home"
	if len(args) > 0 {
		command = args[0]
	}
	if command != "bible" && command != "home" && (len(args) != 1 || (command != "login" && command != "tasks" && command != "notes" && command != "people" && command != "ask" && command != "calendar" && command != "stream" && command != "health")) {
		return errors.New(usage)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	c, err := newClient(filepath.Join(home, ".config", "lake"))
	if err != nil {
		return err
	}
	if command == "login" {
		return login(c)
	}
	if err := readJSON(filepath.Join(c.dir, "session.json"), &c.session); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("run lake login first")
		}
		return fmt.Errorf("read session.json: %w", err)
	}
	var model tea.Model = newTasks(c)
	switch command {
	case "home":
		model = newHome(c)
	case "notes":
		model = newNotes(c)
	case "people":
		model = newPeople(c)
	case "ask":
		model = newAsk(c)
	case "calendar":
		model = newCalendar(c)
	case "stream":
		model = newStream(c)
	case "health":
		model = newHealth(c)
	case "bible":
		model = newBible(c, strings.Join(args[1:], " "))
	}
	_, err = tea.NewProgram(model, tea.WithAltScreen()).Run()
	return err
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "lake:", err)
		os.Exit(1)
	}
}
