package remote

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// mapGetenv returns a getenv that answers from variables.
func mapGetenv(variables map[string]string) func(string) string {
	return func(name string) string { return variables[name] }
}

func TestGuestEnvironmentCrossesOnlyTheListedVariables(t *testing.T) {
	variables, rewrites, err := GuestEnvironment(mapGetenv(map[string]string{
		"SOURCE_DATE_EPOCH": "1758067200",
		"https_proxy":       "http://proxy.example:3128",
		"no_proxy":          "localhost,127.0.0.1",
		"PATH":              `C:\Windows`,
		"PYTHONPATH":        `C:\python`,
		"FROSTROOT_QEMU":    `C:\qemu`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := []Variable{
		{Name: "SOURCE_DATE_EPOCH", Value: "1758067200"},
		{Name: "https_proxy", Value: "http://proxy.example:3128"},
		{Name: "no_proxy", Value: "localhost,127.0.0.1"},
	}
	if !slices.Equal(variables, want) {
		t.Errorf("variables %v, want %v", variables, want)
	}
	if len(rewrites) != 0 {
		t.Errorf("rewrites %v, want none", rewrites)
	}
}

// TestGuestEnvironmentRewritesALoopbackProxy: the guest's 127.0.0.1 is the
// guest, and the host's loopback is 10.0.2.2 there (spike 11). What is said
// of the rewrite holds the new host and port and none of the credentials.
func TestGuestEnvironmentRewritesALoopbackProxy(t *testing.T) {
	cases := []struct {
		value, wantValue, wantAddress string
	}{
		{"http://127.0.0.1:3128", "http://10.0.2.2:3128", "10.0.2.2:3128"},
		{"http://LocalHost:3128/", "http://10.0.2.2:3128/", "10.0.2.2:3128"},
		{"http://user:s3cret@127.0.0.1:3128", "http://user:s3cret@10.0.2.2:3128", "10.0.2.2:3128"},
		{"127.0.0.1:8080", "10.0.2.2:8080", "10.0.2.2:8080"},
		{"http://localhost", "http://10.0.2.2", "10.0.2.2"},
	}
	for _, testCase := range cases {
		variables, rewrites, err := GuestEnvironment(mapGetenv(map[string]string{"http_proxy": testCase.value}))
		if err != nil {
			t.Fatal(err)
		}
		if len(variables) != 1 || variables[0].Value != testCase.wantValue {
			t.Errorf("%q became %v, want %q", testCase.value, variables, testCase.wantValue)
		}
		if len(rewrites) != 1 || rewrites[0] != (Rewrite{Name: "http_proxy", Address: testCase.wantAddress}) {
			t.Errorf("%q said %v, want http_proxy at %s", testCase.value, rewrites, testCase.wantAddress)
		}
		for _, rewrite := range rewrites {
			if strings.Contains(rewrite.Address, "s3cret") || strings.Contains(rewrite.Address, "user") {
				t.Errorf("the rewrite of %q quotes its credentials: %v", testCase.value, rewrite)
			}
		}
	}
	for _, value := range []string{"http://proxy.example:3128", "http://127.0.0.2:3128", "http://10.0.2.2:3128"} {
		if _, rewrites, err := GuestEnvironment(mapGetenv(map[string]string{"http_proxy": value})); err != nil || len(rewrites) != 0 {
			t.Errorf("%q was rewritten: %v, %v", value, rewrites, err)
		}
	}
	// Windows reads both spellings as one variable, and it is said once.
	both := mapGetenv(map[string]string{"http_proxy": "http://127.0.0.1:3128", "HTTP_PROXY": "http://127.0.0.1:3128"})
	if _, rewrites, err := GuestEnvironment(both); err != nil || len(rewrites) != 1 {
		t.Errorf("one proxy in two spellings said %v, %v; want once", rewrites, err)
	}
}

// TestGuestEnvironmentNeverQuotesAValue: a value no command line can carry
// is refused by the name of its variable, since the value may hold a
// password.
func TestGuestEnvironmentNeverQuotesAValue(t *testing.T) {
	_, _, err := GuestEnvironment(mapGetenv(map[string]string{"https_proxy": "http://user:s3cret@proxy\n:3128"}))
	if !errors.Is(err, ErrProxyValue) {
		t.Fatalf("error = %v, want ErrProxyValue", err)
	}
	if !strings.Contains(err.Error(), "https_proxy") || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error %q must name the variable and not its value", err)
	}
}

func TestGuestResources(t *testing.T) {
	resources, err := GuestResources(mapGetenv(nil), 16)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Resources{MemoryMiB: 2048, Processors: 4, BootTimeout: 10 * time.Minute}); resources != want {
		t.Errorf("defaults %+v, want %+v", resources, want)
	}
	if resources, err := GuestResources(mapGetenv(nil), 2); err != nil || resources.Processors != 2 {
		t.Errorf("on a host of 2 processors the guest got %d, %v", resources.Processors, err)
	}
	resources, err = GuestResources(mapGetenv(map[string]string{MemoryVariable: "4096", ProcessorsVariable: "8", BootTimeoutVariable: "20m"}), 16)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Resources{MemoryMiB: 4096, Processors: 8, BootTimeout: 20 * time.Minute}); resources != want {
		t.Errorf("set %+v, want %+v", resources, want)
	}
	for name, value := range map[string]string{
		MemoryVariable:      "2G",
		ProcessorsVariable:  "17",
		BootTimeoutVariable: "-1m",
	} {
		if _, err := GuestResources(mapGetenv(map[string]string{name: value}), 16); !errors.Is(err, ErrVMSetting) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s=%s: error = %v, want ErrVMSetting naming it", name, value, err)
		}
	}
	if _, err := GuestResources(mapGetenv(map[string]string{MemoryVariable: "512"}), 16); !errors.Is(err, ErrVMSetting) {
		t.Errorf("512 MiB: error = %v, want ErrVMSetting", err)
	}
}
