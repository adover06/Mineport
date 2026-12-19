package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/adover06/mineport/internal/auth"
	"github.com/adover06/mineport/internal/config"
)

const webUsage = `usage: craftboxctl web passwd [-stdin]
  Set the web dashboard admin password. Run as the craftbox user:
    sudo -u craftbox craftboxctl web passwd
  -stdin reads the password from the first line of standard input (for installers).
  Changing the password logs out existing browser sessions when craftboxd restarts.`

func cmdWeb(args []string) error {
	if len(args) < 1 || args[0] != "passwd" {
		return errors.New(webUsage)
	}
	fromStdin := len(args) > 1 && args[1] == "-stdin"
	cfg, err := config.Load(config.DefaultPath)
	if err != nil {
		return err
	}
	var pw string
	if fromStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return errors.New("no password on stdin")
		}
		pw = strings.TrimRight(line, "\r\n")
	} else {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("not a terminal; use -stdin")
		}
		fmt.Fprint(os.Stderr, "New admin password: ")
		a, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return err
		}
		fmt.Fprint(os.Stderr, "Repeat: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return err
		}
		if string(a) != string(b) {
			return errors.New("passwords do not match")
		}
		pw = string(a)
	}
	if err := auth.ValidatePassword(pw); err != nil {
		return err
	}
	if err := (auth.PasswordFile{Path: cfg.Web.PasswordFile}).Set(pw); err != nil {
		return err
	}
	fmt.Println("admin password saved to", cfg.Web.PasswordFile)
	return nil
}
