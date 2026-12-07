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

// initKDF lets tests lower the PBKDF2 work factor. Production uses the
// secret package default (210000).
var initKDF *secret.KDFOptions

func kdfOptions() *secret.KDFOptions { return initKDF }

// PassAddCommand implements `supd ctl pass-add <key>`. The secret is
// only ever read from stdin or an inherited file descriptor; it is never
// accepted as an argument or flag, so it cannot leak through ps, shell
// history or an audit log. A password (or --password-fd) is required when
// the store is encrypted, and to initialize a new store.
type PassAddCommand struct {
	Dir        string `long:"dir" description:"secret store directory (default $SUPD_SECRET_DIR or /var/supd/secret)"`
	Force      bool   `long:"force" description:"overwrite an existing key"`
	FD         int    `long:"fd" default:"-1" description:"read the secret from this inherited file descriptor instead of stdin"`
	PasswordFD int    `long:"password-fd" default:"-1" description:"read the password from this inherited file descriptor (one or two lines)"`
}

// PassGetCommand implements `supd ctl pass-get <key>`.
type PassGetCommand struct {
	Dir        string `long:"dir" description:"secret store directory (default $SUPD_SECRET_DIR or /var/supd/secret)"`
	Base64     bool   `long:"base64" description:"emit standard base64 instead of the raw bytes"`
	PasswordFD int    `long:"password-fd" default:"-1" description:"read the password from this inherited file descriptor"`
}

// PassDelCommand implements `supd ctl pass-del <key>`. Deletion does not
// need the password: it only removes files and reveals no plaintext.
type PassDelCommand struct {
	Dir           string `long:"dir" description:"secret store directory (default $SUPD_SECRET_DIR or /var/supd/secret)"`
	IgnoreMissing bool   `long:"ignore-missing" description:"exit 0 when the key does not exist"`
}

// PassMigrateCommand initializes the encrypted store and converts every
// legacy plaintext record.
type PassMigrateCommand struct {
	Dir        string `long:"dir" description:"secret store directory (default $SUPD_SECRET_DIR or /var/supd/secret)"`
	PasswordFD int    `long:"password-fd" default:"-1" description:"read the password from this inherited file descriptor (one or two lines)"`
}

// PassRekeyCommand re-wraps the store DEK with a new password. Records
// are not re-encrypted, so the operation is fast and crash-safe.
type PassRekeyCommand struct {
	Dir           string `long:"dir" description:"secret store directory (default $SUPD_SECRET_DIR or /var/supd/secret)"`
	OldPasswordFD int    `long:"old-password-fd" default:"-1" description:"read the old password from this inherited file descriptor"`
	NewPasswordFD int    `long:"new-password-fd" default:"-1" description:"read the new password from this inherited file descriptor (two lines)"`
}

var (
	passAddCommand     PassAddCommand
	passGetCommand     PassGetCommand
	passDelCommand     PassDelCommand
	passMigrateCommand PassMigrateCommand
	passRekeyCommand   PassRekeyCommand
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
	if err := runPassGet(c, key, os.Stdout, os.Stderr, RealTerminal{}); err != nil {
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

func (c *PassMigrateCommand) Execute(args []string) error {
	if err := runPassMigrate(c, os.Stdout, os.Stderr, RealTerminal{}); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	return nil
}

func (c *PassRekeyCommand) Execute(args []string) error {
	if err := runPassRekey(c, os.Stdout, os.Stderr, RealTerminal{}); err != nil {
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

// runPassAdd is the testable body of pass-add.
func runPassAdd(c *PassAddCommand, key string, stdin *os.File, stdout, stderr io.Writer, term Terminal) error {
	var r *bufio.Reader
	if stdin != nil && term != nil && term.IsTerminal(stdin) {
		r = bufio.NewReader(stdin)
	}
	data, err := readSecretInput(stdin, c.FD, term, r, stderr)
	if err != nil {
		return err
	}
	defer secret.ZeroBytes(data)
	if secret.IsEmptyValue(data) {
		return secret.ErrEmpty
	}

	store := secret.New(c.Dir)
	encrypted, err := store.IsEncrypted()
	if err != nil {
		return err
	}
	var vault *secret.Vault
	if encrypted {
		password, perr := readPassword(term, c.PasswordFD, r, []string{"Password: "}, stderr)
		if perr != nil {
			return perr
		}
		vault, err = store.Unlock(password)
		secret.ZeroBytes(password)
		if err != nil {
			return err
		}
	} else {
		has, herr := store.HasRecords()
		if herr != nil {
			return herr
		}
		if has {
			return fmt.Errorf("保险库中已有明文记录，请先运行: supd ctl pass-migrate")
		}
		password, perr := readPassword(term, c.PasswordFD, r,
			[]string{"Password: ", "Confirm password: "}, stderr)
		if perr != nil {
			return perr
		}
		vault, err = store.InitEncryption(password, kdfOptions())
		secret.ZeroBytes(password)
		if err != nil {
			return err
		}
	}
	defer vault.Close()

	path, created, err := vault.Add(key, data, c.Force)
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

func runPassGet(c *PassGetCommand, key string, stdout, stderr io.Writer, term Terminal) error {
	store := secret.New(c.Dir)
	encrypted, err := store.IsEncrypted()
	if err != nil {
		return err
	}
	var data []byte
	if encrypted {
		password, perr := readPassword(term, c.PasswordFD, nil, []string{"Password: "}, stderr)
		if perr != nil {
			return perr
		}
		vault, uerr := store.Unlock(password)
		secret.ZeroBytes(password)
		if uerr != nil {
			return uerr
		}
		data, err = vault.Get(key)
		vault.Close()
	} else {
		data, err = store.Get(key)
		if err == nil {
			fmt.Fprintln(stderr, "warning: 保险库未加密（明文），建议运行 supd ctl pass-migrate")
		}
	}
	if err != nil {
		return err
	}
	defer secret.ZeroBytes(data)
	if c.Base64 {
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

func runPassMigrate(c *PassMigrateCommand, stdout, stderr io.Writer, term Terminal) error {
	store := secret.New(c.Dir)
	encrypted, err := store.IsEncrypted()
	if err != nil {
		return err
	}
	prompts := []string{"Password: "}
	if !encrypted {
		prompts = []string{"Password: ", "Confirm password: "}
	}
	password, err := readPassword(term, c.PasswordFD, nil, prompts, stderr)
	if err != nil {
		return err
	}
	defer secret.ZeroBytes(password)
	converted, already, err := store.Migrate(password, kdfOptions())
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "encrypted %d record(s), %d already encrypted\n", converted, already)
	return nil
}

func runPassRekey(c *PassRekeyCommand, stdout, stderr io.Writer, term Terminal) error {
	store := secret.New(c.Dir)
	oldPassword, err := readPassword(term, c.OldPasswordFD, nil, []string{"Old password: "}, stderr)
	if err != nil {
		return err
	}
	defer secret.ZeroBytes(oldPassword)
	newPassword, err := readPassword(term, c.NewPasswordFD, nil,
		[]string{"New password: ", "Confirm new password: "}, stderr)
	if err != nil {
		return err
	}
	defer secret.ZeroBytes(newPassword)
	if err := store.Rekey(oldPassword, newPassword); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "rekey done")
	return nil
}

// readSecretInput selects the secret input channel:
//   - fd >= 0: the inherited descriptor, read verbatim;
//   - stdin is a TTY: no-echo prompt with a confirmation;
//   - otherwise: stdin bytes verbatim.
func readSecretInput(stdin *os.File, fd int, term Terminal, r *bufio.Reader, stderr io.Writer) ([]byte, error) {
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
		if r == nil {
			r = bufio.NewReader(stdin)
		}
		return promptSecretTwice(stdin, term, r, stderr)
	}
	return readLimited(stdin)
}

func promptSecretTwice(stdin *os.File, term Terminal, r *bufio.Reader, stderr io.Writer) ([]byte, error) {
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

// readPassword reads one password, or reads it twice and compares when
// prompts contains two labels. It never writes the password anywhere but
// the returned buffer; callers must zero it.
func readPassword(term Terminal, fd int, r *bufio.Reader, prompts []string, stderr io.Writer) ([]byte, error) {
	if len(prompts) == 0 {
		prompts = []string{"Password: "}
	}
	if fd >= 0 {
		f := os.NewFile(uintptr(fd), fmt.Sprintf("password-fd-%d", fd))
		if f == nil {
			return nil, fmt.Errorf("无法打开密码文件描述符 %d", fd)
		}
		defer f.Close()
		lineReader := bufio.NewReader(f)
		first, err := readPasswordLine(lineReader)
		if err != nil {
			return nil, err
		}
		if len(prompts) == 1 {
			return first, nil
		}
		second, err := readPasswordLine(lineReader)
		if err != nil {
			secret.ZeroBytes(first)
			return nil, err
		}
		if !bytes.Equal(first, second) {
			secret.ZeroBytes(first)
			secret.ZeroBytes(second)
			return nil, errors.New("两次输入的密码不一致")
		}
		secret.ZeroBytes(second)
		return first, nil
	}
	if term == nil {
		return nil, errors.New("无法从非终端读取密码，请使用 --password-fd（pass-rekey 用 --old-password-fd/--new-password-fd）")
	}
	// Prefer stdin when it is a terminal. When the secret itself arrives on
	// a pipe, /dev/tty still lets a human type the password without mixing
	// it into the secret stream.
	tty := os.Stdin
	if !term.IsTerminal(tty) {
		f, err := os.Open("/dev/tty")
		if err != nil {
			return nil, errors.New("无法从非终端读取密码，请使用 --password-fd（pass-rekey 用 --old-password-fd/--new-password-fd）")
		}
		tty = f
		defer f.Close()
	}
	if !term.IsTerminal(tty) {
		return nil, errors.New("无法从非终端读取密码，请使用 --password-fd（pass-rekey 用 --old-password-fd/--new-password-fd）")
	}
	if r == nil {
		r = bufio.NewReader(tty)
	}
	first, err := term.ReadSecret(tty, r, prompts[0], stderr)
	if err != nil {
		return nil, err
	}
	if len(prompts) == 1 {
		return first, nil
	}
	second, err := term.ReadSecret(tty, r, prompts[1], stderr)
	if err != nil {
		secret.ZeroBytes(first)
		return nil, err
	}
	if !bytes.Equal(first, second) {
		secret.ZeroBytes(first)
		secret.ZeroBytes(second)
		return nil, errors.New("两次输入的密码不一致")
	}
	secret.ZeroBytes(second)
	return first, nil
}

func readPasswordLine(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadBytes('\n')
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("读取密码失败: %v", err)
	}
	line = trimLineEnding(line)
	if len(line) == 0 {
		if err == io.EOF {
			return nil, io.EOF
		}
		return nil, secret.ErrEmptyPassword
	}
	if len(line) > secret.MaxPasswordSize {
		secret.ZeroBytes(line)
		return nil, fmt.Errorf("密码过长（最多 %d 字节）", secret.MaxPasswordSize)
	}
	return line, nil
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
