package ctl

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/gwaysys/supd/internal/config"
	"github.com/gwaysys/supd/internal/rpcclient"
	"github.com/gwaysys/supd/internal/svc"
	"github.com/gwaysys/supd/internal/types"

	"github.com/gwaylib/errors"
	"github.com/hpcloud/tail"
	"github.com/jessevdk/go-flags"
)

// current only support ctl status
func JsonOutput(data interface{}) {
	json.NewEncoder(os.Stdout).Encode(data)
}

type CtlCommand struct {
	ServerUrl string `short:"s" long:"serverurl" description:"unix socket URL on which supd is listening (default unix:///var/supd/supd.sock)"`
	User      string `short:"u" long:"user" description:"deprecated and ignored: supd uses unix socket file permissions"`
	Password  string `short:"P" long:"password" description:"deprecated and ignored: supd uses unix socket file permissions"`
	Verbose   bool   `short:"v" long:"verbose" description:"Show verbose debug information"`
	Encode    string `short:"o" long:"output" description:"set output encode for ctl command, value is txt or json, default is txt"`

	Follow bool `short:"f" long:"follow" description:"The -f option causes tail to not stop when end of file is reached."`
}

type StatusCommand struct {
}

type StartCommand struct {
}

type StopCommand struct {
}

type RestartCommand struct {
}

type ShutdownCommand struct {
}

type ReloadCommand struct {
}

type InstallCommand struct {
	Name string `short:"n" description:"if -n not set, the bin name will be used."`
}

type RemoveCommand struct {
}

type PidCommand struct {
}

type SignalCommand struct {
}
type SetEnvCommand struct {
}
type GetEnvCommand struct {
}
type TailCommand struct {
	Follow bool `short:"f" description:"The -f option causes tail to not stop when end of file is reached."`
}

var ctlCommand CtlCommand
var statusCommand StatusCommand
var startCommand StartCommand
var stopCommand StopCommand
var restartCommand RestartCommand
var shutdownCommand ShutdownCommand
var reloadCommand ReloadCommand
var installCommand InstallCommand
var removeCommand RemoveCommand
var setEnvCommand SetEnvCommand
var getEnvCommand GetEnvCommand
var pidCommand PidCommand
var signalCommand SignalCommand
var tailCommand TailCommand

func (x *CtlCommand) getServerUrl() string {
	cfg, _ := svc.FindSupervisordConf()

	if x.ServerUrl != "" {
		return x.ServerUrl
	} else if _, err := os.Stat(cfg); err == nil {
		config := config.NewConfig(cfg)
		config.Load()
		if entry, ok := config.GetSupervisorctl(); ok {
			serverurl := entry.GetString("serverurl", "")
			if serverurl != "" {
				return serverurl
			}
		}
	}
	return "unix:///var/supd/supd.sock"
}

// validateServerURL enforces the unix-only transport. A legacy http:// (or any
// other scheme) serverurl must fail loudly instead of silently falling back to
// a network dial.
func validateServerURL(raw string) error {
	if raw == "" {
		return fmt.Errorf("仅支持 unix socket，serverurl 为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("仅支持 unix socket，serverurl 解析失败: %v", err)
	}
	if u.Scheme != "unix" {
		return fmt.Errorf("仅支持 unix socket（形如 unix:///var/supd/supd.sock），不支持: %s", raw)
	}
	if u.Path == "" {
		return fmt.Errorf("仅支持 unix socket 文件路径，serverurl 缺少路径: %s", raw)
	}
	return nil
}

func (x *CtlCommand) createRpcClient() *rpcclient.RPCClient {
	serverurl := x.getServerUrl()
	if err := validateServerURL(serverurl); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if x.User != "" || x.Password != "" {
		fmt.Fprintln(os.Stderr, "warning: -u/--user and -P/--password are ignored; supd only supports a unix socket and relies on its file permissions")
	}
	rpcc, err := rpcclient.NewRPCClient(serverurl, x.Verbose)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	return rpcc
}

// get the status of processes
func (x *CtlCommand) status(rpcc *rpcclient.RPCClient, processes []string) {
	processesMap := make(map[string]bool)
	for _, process := range processes {
		processesMap[process] = true
	}
	ret, err := rpcc.GetAllProcessInfo()
	if err != nil {
		x.PrintErr(errors.As(err))
		os.Exit(1)
		return
	}
	x.showProcessInfo(ret.AllProcessInfo, processesMap)
}

// start or stop the processes
// verb must be: start or stop
func (x *CtlCommand) startStopProcesses(rpcc *rpcclient.RPCClient, verb string, processes []string) {
	state := map[string]string{
		"start":   "started",
		"stop":    "stopped",
		"restart": "restarted",
	}
	x._startStopProcesses(rpcc, verb, processes, state[verb], true)
}

func (x *CtlCommand) _startStopProcesses(rpcc *rpcclient.RPCClient, verb string, processes []string, state string, showProcessInfo bool) {
	if len(processes) <= 0 {
		fmt.Printf("Please specify process for %s\n", verb)
	}
	for _, pname := range processes {
		if pname == "all" {
			reply, err := rpcc.ChangeAllProcessState(verb)
			if err == nil {
				if showProcessInfo {
					x.showProcessInfo(reply.AllProcessInfo, make(map[string]bool))
				}
			} else {
				fmt.Printf("Fail to change all process state to %s", state)
			}
		} else {
			if reply, err := rpcc.ChangeProcessState(verb, pname); err == nil {
				if showProcessInfo {
					fmt.Printf("%s: ", pname)
					if !reply.Success {
						fmt.Printf("not ")
					}
					fmt.Printf("%s\n", state)
				}
			} else {
				fmt.Printf("%s: failed [%v]\n", pname, err)
				os.Exit(1)
			}
		}
	}
}

func (x *CtlCommand) restartProcesses(rpcc *rpcclient.RPCClient, processes []string) {
	x._startStopProcesses(rpcc, "restart", processes, "restarted", true)
}

// shutdown the supervisord
func (x *CtlCommand) shutdown(rpcc *rpcclient.RPCClient) {
	if reply, err := rpcc.Shutdown(); err == nil {
		if reply.Success {
			fmt.Printf("Shut Down\n")
		} else {
			fmt.Printf("Hmmm! Something gone wrong?!\n")
		}
	} else {
		os.Exit(1)
	}
}

// reload all the programs in the supervisord
func (x *CtlCommand) reload(rpcc *rpcclient.RPCClient) {
	if reply, err := rpcc.ReloadConfig(); err == nil {

		if len(reply.AddedGroup) > 0 {
			fmt.Printf("Added Groups: %s\n", strings.Join(reply.AddedGroup, ","))
		}
		if len(reply.ChangedGroup) > 0 {
			fmt.Printf("Changed Groups: %s\n", strings.Join(reply.ChangedGroup, ","))
		}
		if len(reply.RemovedGroup) > 0 {
			fmt.Printf("Removed Groups: %s\n", strings.Join(reply.RemovedGroup, ","))
		}
	} else {
		os.Exit(1)
	}
}

func (x *CtlCommand) install(rpcc *rpcclient.RPCClient, appName string, args []string) {
	if len(args) < 1 {
		x.Println("install exec_path [-args]")
		return
	}
	absBin, err := filepath.Abs(args[0])
	if err != nil {
		x.PrintErr(errors.As(err))
		return
	}
	absDir := filepath.Dir(absBin)

	if len(appName) == 0 {
		appName = filepath.Base(absBin)
	}
	extName := filepath.Ext(appName)
	if len(extName) > 0 {
		appName = appName[:len(appName)-len(extName)]
	}
	curUser, err := user.Current()
	if err != nil {
		x.PrintErr(errors.As(err))
		return
	}

	iniName := appName + ".ini"
	iniData := []byte(RenderProgramIni(appName, curUser.Username, absDir, strings.Join(args, " ")))

	// install
	if _, err := rpcc.Install(&rpcclient.InstallArg{IniName: iniName, IniData: iniData}); err != nil {
		x.PrintErr(errors.As(err))
		return
	}
	x.Println("Install done, need call reload next for running")
}

// RenderProgramIni builds the body of a program:xxx ini section for
// `supd ctl install <exec_path> [--args]`. It is exported so other
// packages (notably the setup installer) can reuse the same template
// without duplicating the literal format string.
//
//	appName: program name without extension (e.g. "myapp")
//	username: OS user the program runs as
//	absDir: absolute directory containing the executable
//	command: full command line including any flags the user passed
//
// The output is wrapped with leading and trailing newlines so it can be
// dropped into an ini file without polluting adjacent sections.
func RenderProgramIni(appName, username, absDir, command string) string {
	return fmt.Sprintf(`
[program:%s]
user=%s
environment=PRJ_ROOT=$PRJ_ROOT,LD_LIBRARY_PATH=""
directory=%s
command=%s
autostart=true
autorestart=true
startsecs=3
startretries=3
exitcodes=0,2
stopsignal=TERM
stopwaitsecs=10
stdout_logfile=$PRJ_ROOT/var/log/%s.logfile.stdout
stdout_logfile_maxbytes=10MB
stdout_logfile_backups=10
stdout_logfile=$PRJ_ROOT/var/log/%s.logfile.stdout
stderr_logfile_maxbytes=10MB
stderr_logfile_backups=10
`, appName, username, absDir, command, appName, appName)
}
func (x *CtlCommand) remove(rpcc *rpcclient.RPCClient, args []string) {
	if len(args) < 1 {
		x.Println("need remove name")
		return
	}
	if _, err := rpcc.Remove(&rpcclient.RemoveArg{Name: args[0]}); err != nil {
		x.PrintErr(errors.As(err))
		return
	}
	x.Println("Remove done")
}

func (x *CtlCommand) setEnv(rpcc *rpcclient.RPCClient, args []string) {
	if len(args) < 2 {
		x.Println("need two args for [key value]")
		return
	}
	if _, err := rpcc.SetEnv(&rpcclient.SetEnvArg{Key: args[0], Value: args[1]}); err != nil {
		x.PrintErr(errors.As(err))
		return
	}
}
func (x *CtlCommand) getEnv(rpcc *rpcclient.RPCClient, args []string) {
	if len(args) < 1 {
		x.Println("need env key")
		return
	}
	ret, err := rpcc.GetEnv(&rpcclient.GetEnvArg{Key: args[0]})
	if err != nil {
		x.PrintErr(errors.As(err))
		return
	}
	x.Println(ret.Value)
}

// send signal to one or more processes
func (x *CtlCommand) signal(rpcc *rpcclient.RPCClient, args []string) {
	if len(args) < 1 {
		x.Println("need sig_name, process_name...")
		return
	}
	sig_name, processes := args[1], args[2:]
	for _, process := range processes {
		if process == "all" {
			reply, err := rpcc.SignalAllProcesses(&rpcclient.SignalAllProcessesArg{
				Signal: sig_name,
			})
			if err == nil {
				x.showProcessInfo(reply.AllProcessInfo, make(map[string]bool))
			} else {
				fmt.Printf("Fail to send signal %s to all process", sig_name)
				os.Exit(1)
			}
		} else {
			reply, err := rpcc.SignalProcess(&rpcclient.SignalProcessArg{
				ProcName: process,
				Signal:   sig_name,
			})
			if err == nil && reply.Success {
				fmt.Printf("Succeed to send signal %s to process %s\n", sig_name, process)
			} else {
				fmt.Printf("Fail to send signal %s to process %s\n", sig_name, process)
				os.Exit(1)
			}
		}
	}
}

// get the pid of running program
func (x *CtlCommand) getPid(rpcc *rpcclient.RPCClient, process string) {
	ret, err := rpcc.GetProcessInfo(&rpcclient.GetProcessInfoArg{Name: process})
	if err != nil {
		fmt.Printf("program '%s' not found\n", process)
		os.Exit(1)
		return
	}
	fmt.Printf("%d\n", ret.ProcessInfo.Pid)
}

// check if group name should be displayed
func (x *CtlCommand) showGroupName() bool {
	val, ok := os.LookupEnv("SUPERVISOR_GROUP_DISPLAY")
	if !ok {
		return false
	}

	val = strings.ToLower(val)
	return val == "yes" || val == "true" || val == "y" || val == "t" || val == "1"
}

func (x *CtlCommand) showProcessInfo(allInfo []types.ProcessInfo, processesMap map[string]bool) {
	if x.Encode == "json" {
		JsonOutput(allInfo)
		return
	}

	for _, pinfo := range allInfo {
		description := pinfo.Description
		if x.inProcessMap(&pinfo, processesMap) {
			processName := pinfo.GetFullName()
			if !x.showGroupName() {
				processName = pinfo.Name
			}
			fmt.Printf("%s%-33s %-10s%s%s\n", x.getANSIColor(pinfo.Statename), processName, pinfo.Statename, description, "\x1b[0m")
		}
	}
}

func (x *CtlCommand) inProcessMap(procInfo *types.ProcessInfo, processesMap map[string]bool) bool {
	if len(processesMap) <= 0 {
		return true
	}
	for procName, _ := range processesMap {
		if procName == procInfo.Name || procName == procInfo.GetFullName() {
			return true
		}

		// check the wildcast '*'
		pos := strings.Index(procName, ":")
		if pos != -1 {
			groupName := procName[0:pos]
			programName := procName[pos+1:]
			if programName == "*" && groupName == procInfo.Group {
				return true
			}
		}
	}
	return false
}

func (x *CtlCommand) getANSIColor(statename string) string {
	if statename == "RUNNING" {
		// green
		return "\x1b[0;32m"
	} else if statename == "BACKOFF" || statename == "FATAL" {
		// red
		return "\x1b[0;31m"
	} else {
		// yellow
		return "\x1b[1;33m"
	}
}

func (c *StatusCommand) Execute(args []string) error {
	ctlCommand.status(ctlCommand.createRpcClient(), args)
	return nil
}

func (c *StartCommand) Execute(args []string) error {
	ctlCommand.startStopProcesses(ctlCommand.createRpcClient(), "start", args)
	return nil
}

func (c *StopCommand) Execute(args []string) error {
	ctlCommand.startStopProcesses(ctlCommand.createRpcClient(), "stop", args)
	return nil
}

func (rc *RestartCommand) Execute(args []string) error {
	ctlCommand.restartProcesses(ctlCommand.createRpcClient(), args)
	return nil
}

func (c *ShutdownCommand) Execute(args []string) error {
	ctlCommand.shutdown(ctlCommand.createRpcClient())
	return nil
}

func (c *ReloadCommand) Execute(args []string) error {
	ctlCommand.reload(ctlCommand.createRpcClient())
	return nil
}

func (c *InstallCommand) Execute(args []string) error {
	ctlCommand.install(ctlCommand.createRpcClient(), c.Name, args)
	return nil
}
func (c *InstallCommand) Usage() string {
	return "exec_path [--args] # quick install a template"
}

func (c *RemoveCommand) Execute(args []string) error {
	ctlCommand.remove(ctlCommand.createRpcClient(), args)
	return nil
}
func (c *RemoveCommand) Usage() string {
	return "program_name"
}

func (c *SetEnvCommand) Execute(args []string) error {
	ctlCommand.setEnv(ctlCommand.createRpcClient(), args)
	return nil
}

func (c *GetEnvCommand) Execute(args []string) error {
	ctlCommand.getEnv(ctlCommand.createRpcClient(), args)
	return nil
}

func (c *SignalCommand) Execute(args []string) error {
	ctlCommand.signal(ctlCommand.createRpcClient(), args)
	return nil
}

func (c *PidCommand) Execute(args []string) error {
	ctlCommand.getPid(ctlCommand.createRpcClient(), args[0])
	return nil
}
func (c *TailCommand) Execute(args []string) error {
	if len(args) == 0 {
		fmt.Println("Need process name")
		return nil
	}
	process := args[0]
	std := "stdout"
	if len(args) > 1 {
		std = args[1]
	}
	rpcc := ctlCommand.createRpcClient()
	ret, err := rpcc.GetProcessInfo(&rpcclient.GetProcessInfoArg{Name: process})
	if err != nil {
		fmt.Printf("program '%s' not found\n", process)
		os.Exit(1)
		return nil
	}
	procInfo := ret.ProcessInfo
	fileName := procInfo.StdoutLogfile
	switch std {
	case "stderr":
		fileName = procInfo.StderrLogfile
	}

	fileStat, err := os.Stat(fileName)
	if err != nil {
		fmt.Println(errors.As(err))
		os.Exit(0)
		return nil
	}
	size := fileStat.Size()
	fmt.Printf("tail : %s, size:%d\n", fileName, size)
	offset := int64(1024)
	if size < 1024 {
		offset = size
	}
	t, err := tail.TailFile(fileName, tail.Config{
		Location: &tail.SeekInfo{
			Offset: -offset,
			Whence: os.SEEK_END,
		},
		Logger: tail.DiscardingLogger,
		Follow: c.Follow,
	})
	for line := range t.Lines {
		fmt.Println(line.Text)
	}
	return nil
}

// Register wires the ctl subcommand and its sub-subcommands (status,
// start, stop, restart, shutdown, reload, install, remove, get-env,
// set-env, signal, pid, tail) into the supplied go-flags parser.
//
// The supd root package calls this from its init() so that the global
// `parser` variable does not have to be exported into this package.
func Register(parser *flags.Parser) {
	ctlCmd, _ := parser.AddCommand("ctl",
		"Control a running daemon",
		"The ctl subcommand resembles supervisorctl command of original daemon.",
		&ctlCommand)
	ctlCmd.AddCommand("status",
		"show program status",
		"show all or some program status",
		&statusCommand)
	ctlCmd.AddCommand("start",
		"start programs",
		"start one or more programs",
		&startCommand)
	ctlCmd.AddCommand("stop",
		"stop programs",
		"stop one or more programs",
		&stopCommand)
	ctlCmd.AddCommand("restart",
		"restart programs",
		"restart one or more programs",
		&restartCommand)
	ctlCmd.AddCommand("shutdown",
		"shutdown supervisord",
		"shutdown supervisord",
		&shutdownCommand)
	ctlCmd.AddCommand("reload",
		"reload the programs",
		"reload the programs",
		&reloadCommand)
	ctlCmd.AddCommand("install",
		"install the program",
		"install the program",
		&installCommand)
	ctlCmd.AddCommand("remove",
		"remove the program",
		"remove the program",
		&removeCommand)
	ctlCmd.AddCommand("get-env",
		"get the global env",
		"get the global env",
		&getEnvCommand)
	ctlCmd.AddCommand("set-env",
		"set the global env",
		"set the global env",
		&setEnvCommand)
	ctlCmd.AddCommand("signal",
		"send signal to program",
		"send signal to program",
		&signalCommand)
	ctlCmd.AddCommand("pid",
		"get the pid of specified program",
		"get the pid of specified program",
		&pidCommand)
	ctlCmd.AddCommand("tail",
		"get the log of specified program",
		"get the log of specified program",
		&tailCommand)
	ctlCmd.AddCommand("pass-add",
		"store a secret from stdin (never from argv)",
		"read a secret from stdin or --fd, confirm it on a TTY, and store it atomically",
		&passAddCommand)
	ctlCmd.AddCommand("pass-get",
		"print a stored secret to stdout",
		"print the exact stored bytes (or base64) without adding a newline",
		&passGetCommand)
	ctlCmd.AddCommand("pass-del",
		"delete a stored secret",
		"delete a stored secret and fsync the store directory",
		&passDelCommand)
	ctlCmd.AddCommand("pass-migrate",
		"encrypt legacy plaintext records",
		"initialize or unlock the encrypted store and encrypt every plaintext record",
		&passMigrateCommand)
	ctlCmd.AddCommand("pass-rekey",
		"change the store password",
		"re-wrap the store DEK with a new password (records are not rewritten)",
		&passRekeyCommand)
}
