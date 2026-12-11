package shell

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/term"
)

// hostProgramEnv makes the test program the host program of the tests of
// host commands: a program of the host's that the guest asks to run.
const hostProgramEnv = "MOLA_TEST_HOST_PROGRAM"

func TestMain(m *testing.M) {
	if os.Getenv(hostProgramEnv) == "1" {
		hostProgram(os.Args[1:])
		os.Exit(0)
	}
	// The tests' guests boot the image of MOLA_TEST_DISTRO, an absolute
	// path, else the embedded Debian, whatever mola's own settings say.
	os.Setenv("MOLA_DISTRO", os.Getenv("MOLA_TEST_DISTRO"))
	os.Unsetenv("ROOMETTE_DISTRO")
	os.Exit(m.Run())
}

// hostProgram does what its first argument names, and tells what it was
// given.
func hostProgram(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "host program: no command")
		os.Exit(2)
	}
	stdin, stdout := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	size := func() string {
		if !term.IsTerminal(stdin) || !term.IsTerminal(stdout) {
			return "no terminal"
		}
		cols, rows, _ := term.GetSize(stdout)
		return fmt.Sprintf("terminal %d %d", rows, cols)
	}
	switch args[0] {
	case "args":
		// Each argument as it arrived, and something on the error stream.
		for _, arg := range args[1:] {
			fmt.Printf("%q\n", arg)
		}
		fmt.Fprintln(os.Stderr, "the host program's error")
		os.Exit(7)
	case "pwd":
		dir, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(dir)
	case "env":
		for _, name := range args[1:] {
			if value, ok := os.LookupEnv(name); ok {
				fmt.Printf("%s=%s\n", name, value)
			} else {
				fmt.Printf("%s unset\n", name)
			}
		}
	case "cat":
		// Ends only at the end of its input.
		io.Copy(os.Stdout, os.Stdin)
	case "count":
		n, _ := io.Copy(io.Discard, os.Stdin)
		fmt.Println("read", n)
	case "write":
		n, _ := strconv.Atoi(args[1])
		chunk := make([]byte, 64<<10)
		for i := range chunk {
			chunk[i] = 'x'
		}
		for ; n > 0; n -= len(chunk) {
			os.Stdout.Write(chunk[:min(n, len(chunk))])
		}
	case "exit":
		code, _ := strconv.Atoi(args[1])
		os.Exit(code)
	case "kill":
		// Ended by a signal, as by a crash.
		p, _ := os.FindProcess(os.Getpid())
		p.Kill()
		time.Sleep(time.Minute)
	case "wait":
		// Asked to end, it leaves a file in its directory.
		asked := make(chan os.Signal, 1)
		signal.Notify(asked, os.Interrupt, syscall.SIGTERM)
		fmt.Println("WAITING")
		select {
		case <-asked:
			os.WriteFile("asked to end", nil, 0600)
		case <-time.After(time.Minute):
		}
	case "orphan":
		// A program that it starts keeps its output open after it exits.
		exe, _ := os.Executable()
		child := exec.Command(exe, "hold")
		child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("STARTED")
		os.Exit(3)
	case "hold":
		// Ends at the end of its input, or after a while.
		done := make(chan struct{})
		go func() {
			io.Copy(io.Discard, os.Stdin)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
		}
	case "terminal":
		fmt.Println(size(), "TERM="+os.Getenv("TERM"))
	case "resize":
		fmt.Println("READY")
		for until := time.Now().Add(30 * time.Second); size() != "terminal 42 110" && time.Now().Before(until); {
			time.Sleep(20 * time.Millisecond)
		}
		fmt.Println("NOW", size())
	case "key":
		// Each key is the program's, without a line's end.
		old, err := term.MakeRaw(stdin)
		if err != nil {
			fmt.Println("no raw mode:", err)
			os.Exit(1)
		}
		fmt.Print("PRESS\r\n")
		key := make([]byte, 1)
		os.Stdin.Read(key)
		term.Restore(stdin, old)
		fmt.Printf("KEY %q\n", key)
	case "sleep":
		fmt.Println("SLEEPING")
		time.Sleep(time.Minute)
	default:
		fmt.Fprintln(os.Stderr, "host program: unknown command", args[0])
		os.Exit(2)
	}
}
