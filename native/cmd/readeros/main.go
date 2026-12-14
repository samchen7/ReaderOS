// Command readeros is the single executable of ReaderOS on a device.
//
//	readeros app                    the user interface (library, reader, notes, settings)
//	readeros hardware               the hardware service (light, battery, power, Wi-Fi, USB)
//	readeros recovery-ui            the minimal recovery screen
//	readeros supervise <service>    keep app | hardware | ssh running
//	readeros status [--json]        state of the services
//	readeros selftest [...]         check this installation
//	readeros ctl <command> [...]    talk to the running UI
//	readeros ssh-setup              create the SSH host key, fix permissions
//	readeros paths                  print the directory layout (KEY=value)
//	readeros version
//
// The day-to-day commands (status, restart, logs, rollback, recovery) are
// provided by the shell wrapper /opt/readeros/tools/readeros, which keeps
// working even when this binary does not.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"readeros/internal/lock"
	"readeros/internal/svc"
)

func usage() int {
	fmt.Fprintln(os.Stderr, `usage: readeros <command>
  app | hardware | recovery-ui [--reason TEXT]
  supervise app|hardware|ssh
  status [--json] | selftest [--services] [--ui-walk] [--wifi-scan] [--json]
  ctl ping|state|hits|rescan|quit|poweroff-picture | ctl scan-hold SECONDS | ctl tap X Y | ctl tap-id ID | ctl key next|prev|power|home | ctl screenshot FILE | ctl export-notes [txt|md|json]
  lock status | lock set [PASSCODE] | lock clear       screen lock (4 to 8 digits; without PASSCODE it is read from the input)
  rescue status|on|off                                Wi-Fi and SSH over Wi-Fi as a second way in
  ssh-setup | paths | version | arch
  verify-release DIR | switch-link TARGET LINK | sha256 FILE`)
	return 64
}

func has(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

func value(args []string, flag, def string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return def
}

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 {
		return usage()
	}
	l := svc.LoadLayout()
	rest := args[1:]
	switch args[0] {
	case "version", "--version", "-V":
		fmt.Println("readeros", svc.Version)
		return 0
	case "app":
		return svc.RunUI(l, false, "")
	case "recovery-ui":
		return svc.RunUI(l, true, value(rest, "--reason", ""))
	case "hardware":
		return svc.RunHardware(l)
	case "supervise":
		if len(rest) != 1 {
			return usage()
		}
		return svc.Supervise(l, rest[0])
	case "status":
		st := svc.CollectStatus(l)
		if has(rest, "--json") {
			out, _ := json.MarshalIndent(st, "", "  ")
			fmt.Println(string(out))
		} else {
			svc.PrintStatus(os.Stdout, st)
		}
		if !st.OK {
			return 1
		}
		return 0
	case "selftest":
		checks := svc.Selftest(l, svc.SelftestOptions{Services: has(rest, "--services"), UIWalk: has(rest, "--ui-walk"), WifiScan: has(rest, "--wifi-scan")})
		failed := 0
		for _, c := range checks {
			if c.Status == "fail" {
				failed++
			}
		}
		if has(rest, "--json") {
			out, _ := json.MarshalIndent(map[string]any{"version": svc.Version, "failed": failed, "checks": checks}, "", "  ")
			fmt.Println(string(out))
		} else {
			for _, c := range checks {
				fmt.Printf("%-5s %-22s %s\n", strings.ToUpper(c.Status), c.Name, c.Detail)
			}
			fmt.Printf("selftest: %d checks, %d failed\n", len(checks), failed)
		}
		if failed > 0 {
			return 1
		}
		return 0
	case "ctl":
		return ctl(l, rest)
	case "lock":
		return lockCmd(l, rest)
	case "rescue":
		if len(rest) != 1 {
			return usage()
		}
		switch rest[0] {
		case "status":
			if svc.RescueActive(l) {
				fmt.Println("rescue mode: on")
			} else {
				fmt.Println("rescue mode: off")
			}
			return 0
		case "on", "off":
			log := svc.OpenLog(l.Logs, "rescue", 256, 1)
			if err := svc.SetRescue(l, log, rest[0] == "on", "readeros rescue "+rest[0]); err != nil {
				fmt.Fprintln(os.Stderr, "readeros rescue:", err)
				return 1
			}
			fmt.Println("rescue mode:", rest[0])
			return 0
		}
		return usage()
	case "ssh-setup":
		key, err := svc.EnsureSSHFiles(l, nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, "readeros ssh-setup:", err)
			return 1
		}
		fmt.Println("host key:", key)
		if out, err := exec.Command(l.Dropbear(), "dropbearkey", "-y", "-f", key).Output(); err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				if strings.HasPrefix(line, "Fingerprint:") || strings.HasPrefix(line, "ssh-") {
					fmt.Println(line)
				}
			}
		}
		return 0
	case "switch-link":
		if len(rest) != 2 {
			return usage()
		}
		if err := svc.SwitchLink(rest[0], rest[1]); err != nil {
			fmt.Fprintln(os.Stderr, "readeros switch-link:", err)
			return 1
		}
		return 0
	case "sha256":
		if len(rest) != 1 {
			return usage()
		}
		sum, err := svc.FileSHA256(rest[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "readeros sha256:", err)
			return 1
		}
		fmt.Println(sum)
		return 0
	case "verify-release":
		if len(rest) != 1 {
			return usage()
		}
		m, problems := svc.VerifyRelease(rest[0])
		if len(problems) > 0 {
			for _, p := range problems {
				fmt.Fprintln(os.Stderr, "verify-release:", p)
			}
			return 1
		}
		fmt.Printf("release %s (%s, runtime %s): %d files verified\n", m.Version, m.Arch, m.Runtime, len(m.Files))
		return 0
	case "arch":
		fmt.Println(svc.HostArch())
		return 0
	case "paths":
		fmt.Printf("BASE_DIR=%s\nETC_DIR=%s\nDATA_DIR=%s\nCACHE_DIR=%s\nLOG_DIR=%s\nRUN_DIR=%s\nBOOKS_DIR=%s\nEXPORTS_DIR=%s\nSSH_KEY_DIR=%s\nVERSION=%s\nPREVIOUS=%s\n",
			l.Base, l.Etc, l.Data, l.Cache, l.Logs, l.Run, l.Books, l.Exports, svc.SSHKeyDir(l), l.InstalledVersion(), l.PreviousVersion())
		return 0
	}
	return usage()
}

// lockCmd manages the passcode of the screen lock. It is the way back in
// for an owner who forgot the passcode: SSH needs the key, not the passcode.
func lockCmd(l svc.Layout, args []string) int {
	if len(args) == 0 {
		return usage()
	}
	file := l.LockFile()
	reload := func() { _, _ = svc.CtlCall(l.AppSocket(), svc.CtlRequest{Cmd: "lock-reload"}, 5*time.Second) }
	switch args[0] {
	case "status":
		cfg, err := lock.Load(file)
		switch {
		case err != nil:
			fmt.Fprintln(os.Stderr, "readeros lock:", err)
			return 1
		case cfg == nil:
			fmt.Println("screen lock: off")
		default:
			fmt.Printf("screen lock: on (%d digits, %d wrong attempts since the last unlock)\n", cfg.Digits, lock.LoadAttempts(file).Fails)
		}
		return 0
	case "set":
		pin := ""
		if len(args) > 1 {
			pin = args[1]
		} else {
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			pin = strings.TrimSpace(line)
		}
		if err := lock.Set(file, pin); err != nil {
			fmt.Fprintln(os.Stderr, "readeros lock:", err)
			return 1
		}
		reload()
		fmt.Println("screen lock: on; the passcode is asked for at the next start and wake-up")
		return 0
	case "clear":
		if err := lock.Clear(file); err != nil {
			fmt.Fprintln(os.Stderr, "readeros lock:", err)
			return 1
		}
		reload()
		fmt.Println("screen lock: off")
		return 0
	}
	return usage()
}

func ctl(l svc.Layout, args []string) int {
	if len(args) == 0 {
		return usage()
	}
	req := svc.CtlRequest{Cmd: args[0]}
	num := func(i int) int {
		if i >= len(args) {
			return 0
		}
		n, _ := strconv.Atoi(args[i])
		return n
	}
	switch args[0] {
	case "tap":
		req.X, req.Y = num(1), num(2)
	case "scan-hold": // seconds; 0 ends the hold
		req.X = num(1)
	case "tap-id":
		if len(args) < 2 {
			return usage()
		}
		req.Cmd, req.ID = "tap", args[1]
	case "swipe":
		req.X, req.Y, req.X2, req.Y2 = num(1), num(2), num(3), num(4)
	case "key":
		if len(args) < 2 {
			return usage()
		}
		req.Key = args[1]
	case "screenshot":
		if len(args) < 2 {
			return usage()
		}
		req.Path = args[1]
	case "export-notes":
		if len(args) > 1 {
			req.ID = args[1]
		}
	}
	rep, err := svc.CtlCall(l.AppSocket(), req, 15*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "readeros ctl:", err)
		return 1
	}
	if len(rep.Data) > 0 && string(rep.Data) != "null" {
		var pretty any
		_ = json.Unmarshal(rep.Data, &pretty)
		out, _ := json.MarshalIndent(pretty, "", "  ")
		fmt.Println(string(out))
	} else {
		fmt.Println("ok")
	}
	return 0
}
