package main

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	const usage = "Usage: lake [today|tasks|notes|people|library|calendar|ask|stream|health|login]\n       lake bible [reference]\n       lake capture [text]\n       lake search <words> [--type T] [--area A] [--since D] [--limit N] [--json]\n       lake get <id> [--json]\n       lake me [--part who|fixes|now|hearts] [--json]\nRun lake on its own for the home screen. Add --help after search, get or me for details."
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Println(usage)
		return nil
	}
	command := "home"
	if len(args) > 0 {
		command = args[0]
	}
	takesText := command == "bible" || command == "capture" || command == "search" || command == "get" || command == "me"
	known := slices.Contains([]string{"home", "login", "today", "agenda", "tasks", "notes", "people", "library", "calendar", "ask", "stream", "health", "bible", "capture", "search", "get", "me"}, command)
	if !known || (!takesText && len(args) > 1) {
		return errors.New(usage)
	}
	if (command == "search" || command == "get" || command == "me") && (slices.Contains(args[1:], "--help") || slices.Contains(args[1:], "-h")) {
		switch command {
		case "search":
			fmt.Println(searchUsage)
		case "get":
			fmt.Println(getUsage)
		default:
			fmt.Println(meUsage)
		}
		return nil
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
	if command == "capture" {
		return captureCommand(c, args[1:])
	}
	if err := readJSON(filepath.Join(c.dir, "session.json"), &c.session); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("run lake login first")
		}
		return fmt.Errorf("read session.json: %w", err)
	}
	switch command {
	case "search":
		return searchCommand(c, args[1:], os.Stdout)
	case "get":
		return getCommand(c, args[1:], os.Stdout)
	case "me":
		return meCommand(c, args[1:], os.Stdout)
	}
	var model tea.Model = newTasks(c)
	switch command {
	case "home":
		model = newHome(c)
	case "today":
		model = newToday(c)
	case "agenda":
		model = newAgenda(c)
	case "notes":
		model = newNotes(c)
	case "people":
		model = newPeople(c)
	case "library":
		model = newLibrary(c)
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
	if command != "home" {
		// On its own, a view still opens links in the others.
		names := map[string]string{"today": "Today", "agenda": "Agenda", "notes": "Notes", "people": "People", "library": "Library", "ask": "Ask",
			"calendar": "Calendar", "stream": "Stream", "health": "Health", "bible": "Bible"}
		model = newSingle(c, cmp.Or(names[command], "Tasks"), model)
	}
	_, err = tea.NewProgram(model, tea.WithAltScreen()).Run()
	return err
}

// captureCommand is the lake-capture script: text from the arguments or one
// prompted line, sent to Concierge, with the result printed and notified.
func captureCommand(c *client, args []string) error {
	text := strings.Join(args, " ")
	if len(args) == 0 {
		fmt.Print("\033[38;2;254;80;0m● Lake Capture\033[0m\n› ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		text = line
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	result, err := c.capture(strings.TrimSpace(text))
	notify := func(urgent bool, title, body string) {
		if path, lookErr := exec.LookPath("notify-send"); lookErr == nil {
			flags := []string{title, body}
			if urgent {
				flags = append([]string{"-u", "critical"}, flags...)
			}
			_ = exec.Command(path, flags...).Run()
		}
	}
	if err != nil {
		notify(true, "Lake → Error", err.Error())
		return err
	}
	fmt.Println("Lake → " + result)
	notify(false, "Lake Capture", result)
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "lake:", err)
		os.Exit(1)
	}
}
