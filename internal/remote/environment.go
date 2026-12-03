package remote

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// The environment variables that set the guest's machine, read on the host.
const (
	// MemoryVariable is the guest's memory in MiB.
	MemoryVariable = "FROSTROOT_VM_MEMORY"
	// ProcessorsVariable is the guest's processor count.
	ProcessorsVariable = "FROSTROOT_VM_CPUS"
	// BootTimeoutVariable bounds the wait for the guest to answer, as a Go
	// duration: "10m".
	BootTimeoutVariable = "FROSTROOT_VM_BOOT_TIMEOUT"
)

// The guest's machine when the variables say nothing. Spike 5 never saw a
// build use more than 516 MiB of a guest of 2 GiB, which swapped nothing;
// spike 4 found that 2 GiB and 4 processors in the guest write the bytes 6
// GiB and 8 processors write on Linux.
const (
	defaultMemoryMiB     = 2048
	defaultMaxProcessors = 4
	// minMemoryMiB is the least a guest boots and builds in with room: a
	// quarter of the default, which is still twice what spike 5 saw a
	// build use.
	minMemoryMiB = 1024
)

// ErrVMSetting means a FROSTROOT_VM_* variable says something the guest
// cannot be given. The user can fix it.
var ErrVMSetting = errors.New("unusable guest setting")

// Resources are the guest's machine and how long its boot may take.
type Resources struct {
	MemoryMiB   int
	Processors  int
	BootTimeout time.Duration
}

// GuestResources reads FROSTROOT_VM_MEMORY, FROSTROOT_VM_CPUS and
// FROSTROOT_VM_BOOT_TIMEOUT through getenv, each falling back to its
// default when unset: 2048 MiB, the host's processors up to 4, and 10
// minutes. hostProcessors is the host's count; 0 means runtime.NumCPU. A
// value that is not a whole number, or that the guest cannot be given, is
// an error wrapping ErrVMSetting.
func GuestResources(getenv func(string) string, hostProcessors int) (Resources, error) {
	if hostProcessors <= 0 {
		hostProcessors = runtime.NumCPU()
	}
	resources := Resources{
		MemoryMiB:   defaultMemoryMiB,
		Processors:  max(1, min(hostProcessors, defaultMaxProcessors)),
		BootTimeout: defaultBootTimeout,
	}
	var problems []error
	if value := getenv(MemoryVariable); value != "" {
		memory, err := strconv.Atoi(value)
		switch {
		case err != nil:
			problems = append(problems, fmt.Errorf("%w: %s is %q, not a whole number of MiB", ErrVMSetting, MemoryVariable, value))
		case memory < minMemoryMiB:
			problems = append(problems, fmt.Errorf("%w: %s is %d MiB, and the guest needs at least %d", ErrVMSetting, MemoryVariable, memory, minMemoryMiB))
		default:
			resources.MemoryMiB = memory
		}
	}
	if value := getenv(ProcessorsVariable); value != "" {
		processors, err := strconv.Atoi(value)
		switch {
		case err != nil:
			problems = append(problems, fmt.Errorf("%w: %s is %q, not a whole number", ErrVMSetting, ProcessorsVariable, value))
		case processors < 1 || processors > hostProcessors:
			problems = append(problems, fmt.Errorf("%w: %s is %d, and this machine has %d processors", ErrVMSetting, ProcessorsVariable, processors, hostProcessors))
		default:
			resources.Processors = processors
		}
	}
	if value := getenv(BootTimeoutVariable); value != "" {
		timeout, err := time.ParseDuration(value)
		switch {
		case err != nil:
			problems = append(problems, fmt.Errorf("%w: %s is %q, not a duration such as 10m", ErrVMSetting, BootTimeoutVariable, value))
		case timeout <= 0:
			problems = append(problems, fmt.Errorf("%w: %s is %s, not a time to wait", ErrVMSetting, BootTimeoutVariable, value))
		default:
			resources.BootTimeout = timeout
		}
	}
	if err := errors.Join(problems...); err != nil {
		return Resources{}, err
	}
	return resources, nil
}

// guestVariables are the only variables of the host's environment that
// reach the build in the guest: the frozen instant, and the proxies apt,
// pip and dnf honor, in both the spellings programs read. Nothing else of
// Windows' environment crosses.
var guestVariables = []string{
	"SOURCE_DATE_EPOCH",
	"http_proxy", "HTTP_PROXY",
	"https_proxy", "HTTPS_PROXY",
	"ftp_proxy", "FTP_PROXY",
	"all_proxy", "ALL_PROXY",
	"no_proxy", "NO_PROXY",
}

// hostLoopbackFromGuest is the address at which QEMU's user-mode network
// lets the guest reach the host's 127.0.0.1 (spike 11). The guest's own
// 127.0.0.1 is the guest.
const hostLoopbackFromGuest = "10.0.2.2"

// Variable is one environment variable the build in the guest gets.
type Variable struct {
	Name  string
	Value string
}

// Rewrite says that a proxy variable named the host's loopback and was
// given to the guest at 10.0.2.2. Address is the proxy's new host and port,
// without anything else of the variable's value: credentials stay unsaid.
type Rewrite struct {
	Name    string
	Address string
}

// ErrProxyValue means a variable that would cross to the guest holds a
// byte no command line can carry. The error never quotes the value, which
// may hold a password.
var ErrProxyValue = errors.New("unusable environment variable")

// GuestEnvironment returns the variables the build in the guest gets, read
// through getenv, in a fixed order, the unset ones left out; and the proxy
// variables among them that named the host's loopback, as 127.0.0.1 or
// localhost, which are rewritten to 10.0.2.2. A variable whose value holds
// a NUL or a line break is an error wrapping ErrProxyValue that names the
// variable and not its value.
func GuestEnvironment(getenv func(string) string) ([]Variable, []Rewrite, error) {
	var variables []Variable
	var rewrites []Rewrite
	for _, name := range guestVariables {
		value := getenv(name)
		if value == "" {
			continue
		}
		if strings.ContainsAny(value, "\x00\r\n") {
			return nil, nil, fmt.Errorf("%w: %s holds a NUL or a line break", ErrProxyValue, name)
		}
		if name != "SOURCE_DATE_EPOCH" && !strings.EqualFold(name, "no_proxy") {
			if rewritten, address, ok := rewriteLoopbackProxy(value); ok {
				value = rewritten
				// Windows reads both spellings as one variable: one says it.
				said := len(rewrites) > 0 && strings.EqualFold(rewrites[len(rewrites)-1].Name, name) && rewrites[len(rewrites)-1].Address == address
				if !said {
					rewrites = append(rewrites, Rewrite{Name: name, Address: address})
				}
			}
		}
		variables = append(variables, Variable{Name: name, Value: value})
	}
	return variables, rewrites, nil
}

// rewriteLoopbackProxy returns value with its host replaced by 10.0.2.2
// and that new host and port, when value is a proxy URL, with or without
// its scheme, whose host is 127.0.0.1 or localhost; ok is false otherwise.
func rewriteLoopbackProxy(value string) (rewritten, address string, ok bool) {
	withScheme := value
	if !strings.Contains(value, "://") {
		withScheme = "http://" + value
	}
	parsed, err := url.Parse(withScheme)
	if err != nil {
		return "", "", false
	}
	host := parsed.Hostname()
	if host != "127.0.0.1" && !strings.EqualFold(host, "localhost") {
		return "", "", false
	}
	address = hostLoopbackFromGuest
	if port := parsed.Port(); port != "" {
		address = net.JoinHostPort(hostLoopbackFromGuest, port)
	}
	parsed.Host = address
	rewritten = parsed.String()
	if withScheme != value {
		rewritten = strings.TrimPrefix(rewritten, "http://")
	}
	return rewritten, address, true
}
