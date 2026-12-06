package ctl

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/ioutil"
	"os"

	"github.com/gwaysys/supd/internal/secret"
)

// PassAddCommand implements `supd ctl pass-add <key>`. The secret is
// only ever read from stdin or an inherited file descriptor; it is never
// accepted as an argument or flag, so it cannot leak through ps, shell
// history or an audit log.
type PassAddCommand struct {
	Dir   string `long:"dir" description:"secret store directory (default $SUPD_SECRET_DIR or /var/supd/secret)"`
	Force bool   `long:"force" description:"overwrite an existing key"`
	FD    int    `long:"fd" default:"-1" description:"read the secret from this inherited file descriptor instead of stdin"`
}

// PassGetCommand implements `supd ctl pass-get <key>`.
type PassGetCommand struct {
	Dir    string `long:"dir" description:"secret store directory (default $SUPD_SECRET_DIR or /var/supd/secret)"`
	Base64 bool   `long:"base64" description:"emit standard base64 instead of the raw bytes"`
}

// PassDelCommand implements `supd ctl pass-del <key>`.
type PassDelCommand struct {
	Dir           string `long:"dir" description:"secret store directory (default $SUPD_SECRET_DIR or /var/supd/secret)"`
	IgnoreMissing bool   `long:"ignore-missing" description:"exit 0 when the key does not exist"`
}

var (
	passAddCommand PassAddCommand
	passGetCommand PassGetCommand
	passDelCommand PassDelCommand
)

func (c *PassAddCommand) Execute(args []string) error {
	key, err := singleKeyArg(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}
	if err := runPassAdd(c, key, os.Stdin, os.Stdout, os.Stderr, RealTerminal{}); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	return nil
}

func (c *PassGetCommand) Execute(args []string) error {
	key, err := singleKeyArg(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}
	if err := runPassGet(c, key, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	return nil
}

func (c *PassDelCommand) Execute(args []string) error {
	key, err := singleKeyArg(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}
	if err := runPassDel(c, key, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	return nil
}

func singleKeyArg(args []string) (string, error) {
	if len(args) != 1 {
		return "", fmt.Errorf("用法: 需要且仅需要一个 <key> 参数")
	}
	if err := secret.ValidateKey(args[0]); err != nil {
		return "", err
	}
	return args[0], nil
}

// runPassAdd is the testable body of pass-add. It reads the secret, then
// delegates the storage policy to internal/secret.
func runPassAdd(c *PassAddCommand, key string, stdin *os.File, stdout, stderr io.Writer, term Terminal) error {
	data, err := readSecretInput(stdin, c.FD, term, stderr)
	if err != nil {
		return err
	}
	defer secret.ZeroBytes(data)
	if secret.IsEmptyValue(data) {
		return secret.ErrEmpty
	}
	store := secret.New(c.Dir)
	path, created, err := store.Add(key, data, c.Force)
	if err != nil {
		return err
	}
	if created {
		fmt.Fprintf(stdout, "added key=%s path=%s\n", key, path)
	} else {
		fmt.Fprintf(stdout, "updated key=%s path=%s\n", key, path)
	}
	return nil
}

func runPassGet(c *PassGetCommand, key string, stdout io.Writer) error {
	store := secret.New(c.Dir)
	data, err := store.Get(key)
	if err != nil {
		return err
	}
	defer secret.ZeroBytes(data)
	if c.Base64 {
		// EncodeToString (not base64.NewEncoder) so that no trailing
		// newline is appended: pass-get output is byte-exact.
		_, err = io.WriteString(stdout, base64.StdEncoding.EncodeToString(data))
		return err
	}
	_, err = stdout.Write(data)
	return err
}

func runPassDel(c *PassDelCommand, key string, stdout io.Writer) error {
	store := secret.New(c.Dir)
	existed, _ := store.Exists(key)
	if err := store.Del(key, c.IgnoreMissing); err != nil {
		return err
	}
	if existed {
		fmt.Fprintf(stdout, "deleted key=%s\n", key)
	} else {
		fmt.Fprintf(stdout, "missing key=%s (ignored)\n", key)
	}
	return nil
}

// readSecretInput selects the input channel:
//   - fd >= 0: the inherited descriptor, read verbatim (pipe/file semantics);
//   - stdin is a TTY: no-echo prompt with a confirmation;
//   - otherwise: stdin bytes verbatim (so `printf '%s' "$S" | ...` round-trips).
func readSecretInput(stdin *os.File, fd int, term Terminal, stderr io.Writer) ([]byte, error) {
	if fd >= 0 {
		f := os.NewFile(uintptr(fd), fmt.Sprintf("fd-%d", fd))
		if f == nil {
			return nil, fmt.Errorf("无法打开文件描述符 %d", fd)
		}
		defer f.Close()
		return readLimited(f)
	}
	if stdin == nil {
		return nil, errors.New("stdin 不可用")
	}
	if term != nil && term.IsTerminal(stdin) {
		return promptSecretTwice(stdin, term, stderr)
	}
	return readLimited(stdin)
}

func readLimited(r io.Reader) ([]byte, error) {
	data, err := ioutil.ReadAll(io.LimitReader(r, secret.MaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("读取密钥输入失败: %v", err)
	}
	if len(data) > secret.MaxSize {
		return nil, fmt.Errorf("密钥内容超过上限 %d 字节", secret.MaxSize)
	}
	return data, nil
}

func promptSecretTwice(stdin *os.File, term Terminal, stderr io.Writer) ([]byte, error) {
	r := bufio.NewReader(stdin)
	first, err := term.ReadSecret(stdin, r, "Secret: ", stderr)
	if err != nil {
		return nil, err
	}
	second, err := term.ReadSecret(stdin, r, "Confirm secret: ", stderr)
	if err != nil {
		secret.ZeroBytes(first)
		return nil, err
	}
	if !bytes.Equal(first, second) {
		secret.ZeroBytes(first)
		secret.ZeroBytes(second)
		return nil, errors.New("两次输入的密钥不一致，未写入")
	}
	secret.ZeroBytes(second)
	return first, nil
}
