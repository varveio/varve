// Command standin stands in for varve in the tests of the acceptance
// harness, which need a binary whose behaviour no change to Varve moves.
// Its first argument names what it does:
//
//   - "exit CODE": print "out" and, on standard error, "err"; exit with CODE;
//   - "echo WORD...": print the words on one line;
//   - "env": print the environment, one sorted NAME=value a line;
//   - "cat": copy standard input to standard output;
//   - "serve ADDRESS FILE CODE": listen on the TCP address, then create the
//     file, where "-" leaves either out; print "serving"; at an interrupt
//     print "interrupted" on standard error and exit with CODE;
//   - "pause DURATION": run for that long and exit with code 0;
//   - "linger DURATION ADDRESS": start a stand-in that holds this one's
//     output open, as "hold DURATION ADDRESS" does, and exit with code 0 at
//     once;
//   - "hold DURATION ADDRESS": connect to the TCP address and run until its
//     other end closes the connection, or for that long at most;
//   - "say WORD DURATION ADDRESS": print the word, connect to the TCP
//     address, and exit with code 0 once its other end closes the
//     connection, or with code 70 if that takes longer;
//   - "flood": start a stand-in that prints to this one's output, as
//     "pour" does, and exit with code 0 at once;
//   - "pour": print 64 MiB of lines, more than a socket holds, and exit;
//   - "touch FILE": create the file and exit;
//   - "sleep": run until killed, an interrupt included;
//   - "ignore FILE": ignore interrupts, create the file and run until killed.
//
// Anything else exits with code 64.
package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"time"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

// run does what args name and returns the exit code.
func run(args []string) int {
	if len(args) == 0 {
		return 64
	}

	switch behaviour, rest := args[0], args[1:]; {
	case behaviour == "exit" && len(rest) == 1:
		fmt.Println("out")
		fmt.Fprintln(os.Stderr, "err")
		return number(rest[0])

	case behaviour == "echo":
		fmt.Println(strings.Join(rest, " "))
		return 0

	case behaviour == "env":
		for _, variable := range slices.Sorted(slices.Values(os.Environ())) {
			fmt.Println(variable)
		}
		return 0

	case behaviour == "cat":
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			return failed(err)
		}
		return 0

	case behaviour == "serve" && len(rest) == 3:
		return serve(rest[0], rest[1], number(rest[2]))

	case behaviour == "pause" && len(rest) == 1:
		duration, err := time.ParseDuration(rest[0])
		if err != nil {
			return failed(err)
		}
		time.Sleep(duration)
		return 0

	case behaviour == "linger" && len(rest) == 2:
		holder := exec.Command(os.Args[0], "hold", rest[0], rest[1])
		holder.Stdout = os.Stdout
		holder.Stderr = os.Stderr
		if err := holder.Start(); err != nil {
			return failed(err)
		}
		return 0

	case behaviour == "hold" && len(rest) == 2:
		limit, err := time.ParseDuration(rest[0])
		if err != nil {
			return failed(err)
		}
		return hold(limit, rest[1])

	case behaviour == "say" && len(rest) == 3:
		limit, err := time.ParseDuration(rest[1])
		if err != nil {
			return failed(err)
		}
		return say(rest[0], limit, rest[2])

	case behaviour == "flood" && len(rest) == 0:
		pourer := exec.Command(os.Args[0], "pour")
		pourer.Stdout = os.Stdout
		if err := pourer.Start(); err != nil {
			return failed(err)
		}
		return 0

	case behaviour == "pour" && len(rest) == 0:
		lines := []byte(strings.Repeat(strings.Repeat("x", 1023)+"\n", 1024))
		for range 64 {
			if _, err := os.Stdout.Write(lines); err != nil {
				return failed(err)
			}
		}
		return 0

	case behaviour == "touch" && len(rest) == 1:
		if err := os.WriteFile(rest[0], nil, 0o600); err != nil {
			return failed(err)
		}
		return 0

	case behaviour == "sleep":
		time.Sleep(time.Hour)
		return 0

	case behaviour == "ignore" && len(rest) == 1:
		ignoreInterrupt()
		if err := os.WriteFile(rest[0], nil, 0o600); err != nil {
			return failed(err)
		}
		time.Sleep(time.Hour)
		return 0
	}

	return 64
}

// serve listens on address and creates file, unless either is "-", then
// waits for an interrupt and returns code.
func serve(address, file string, code int) int {
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)

	if address != "-" {
		listener, err := net.Listen("tcp", address)
		if err != nil {
			return failed(err)
		}
		defer listener.Close()
	}
	if file != "-" {
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			return failed(err)
		}
	}
	fmt.Println("serving")

	<-interrupts
	fmt.Fprintln(os.Stderr, "interrupted")

	return code
}

// hold connects to the TCP address and waits until the other end closes the
// connection, or for limit at most. It never closes the connection itself,
// so the other end sees the connection end only when this process does.
func hold(limit time.Duration, address string) int {
	end := time.Now().Add(limit)

	conn, err := net.DialTimeout("tcp", address, limit)
	if err != nil {
		// Nothing can end the wait early, and it is still held.
		time.Sleep(time.Until(end))
		return failed(err)
	}
	if err := conn.SetReadDeadline(end); err != nil {
		return failed(err)
	}
	_, _ = conn.Read(make([]byte, 1))

	return 0
}

// say prints word, connects to the TCP address and waits until the other
// end closes the connection. It fails when that takes longer than limit.
func say(word string, limit time.Duration, address string) int {
	end := time.Now().Add(limit)
	fmt.Println(word)

	conn, err := net.DialTimeout("tcp", address, limit)
	if err != nil {
		return failed(err)
	}
	defer conn.Close()

	if err := conn.SetReadDeadline(end); err != nil {
		return failed(err)
	}
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		return failed(fmt.Errorf("the connection to %s was not closed: %v", address, err))
	}

	return 0
}

// number returns the number text writes, or 64 when it writes none.
func number(text string) int {
	value, err := strconv.Atoi(text)
	if err != nil {
		return 64
	}

	return value
}

// failed reports err and returns the exit code of a stand-in that could not
// do what it was asked.
func failed(err error) int {
	fmt.Fprintln(os.Stderr, err)

	return 70
}
