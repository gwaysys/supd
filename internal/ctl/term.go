package ctl

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
)

// Terminal abstracts the interactive no-echo input path. Tests inject a
// fake implementation so the confirmation flow can be covered without a
// real TTY; production uses RealTerminal.
type Terminal interface {
	IsTerminal(f *os.File) bool
	ReadSecret(f *os.File, r *bufio.Reader, prompt string, errOut io.Writer) ([]byte, error)
}

// RealTerminal drives the kernel terminal discipline.
type RealTerminal struct{}

func (RealTerminal) IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func (RealTerminal) ReadSecret(f *os.File, r *bufio.Reader, prompt string, errOut io.Writer) ([]byte, error) {
	return readSecretNoEcho(f, r, prompt, errOut)
}

// readSecretNoEcho prints the prompt, disables echo, reads one line, then
// restores the terminal via defer. A SIGINT handler restores the termios
// state before exiting 130 so Ctrl-C never leaves the terminal in
// no-echo mode.
func readSecretNoEcho(f *os.File, r *bufio.Reader, prompt string, errOut io.Writer) ([]byte, error) {
	if errOut == nil {
		errOut = os.Stderr
	}
	if f == nil || r == nil {
		return nil, fmt.Errorf("终端输入不可用")
	}
	fmt.Fprint(errOut, prompt)
	restore, err := disableEcho(int(f.Fd()))
	if err != nil {
		fmt.Fprintln(errOut)
		return nil, fmt.Errorf("无法关闭终端回显: %v", err)
	}

	var once sync.Once
	restoreOnce := func() { once.Do(func() { _ = restore() }) }
	defer restoreOnce()

	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, os.Interrupt)
	done := make(chan struct{})
	defer func() {
		signal.Stop(sigc)
		close(done)
	}()
	go func() {
		select {
		case <-sigc:
			restoreOnce()
			fmt.Fprintln(errOut)
			os.Exit(130)
		case <-done:
		}
	}()

	line, readErr := r.ReadBytes('\n')
	fmt.Fprintln(errOut)
	if readErr != nil && readErr != io.EOF {
		return nil, fmt.Errorf("读取终端输入失败: %v", readErr)
	}
	line = trimLineEnding(line)
	if len(line) == 0 && readErr == io.EOF {
		return nil, io.EOF
	}
	return line, nil
}

func trimLineEnding(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
		if len(b) > 0 && b[len(b)-1] == '\r' {
			b = b[:len(b)-1]
		}
	}
	return b
}
