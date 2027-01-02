package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/paularlott/cli"
)

// Which config, server and key a worker uses, shared by the daemon and the
// commands around it (check, install, runner, pause, resume, init).

// findWorkerConfigFile is findConfigFile for the commands that read a
// worker's config.
func findWorkerConfigFile(cmd *cli.Command) string {
	return findWorkerConfig(configFileFor(cmd))
}

// findWorkerConfig is findConfig, except that a skopos-config.toml here
// without a [worker] section (a project's [client], say) does not hide the
// worker's config in ~/.config/skopos.
func findWorkerConfig(cfgPath string) string {
	found := findConfig(cfgPath)
	if cfgPath != configFileName || found != cfgPath || hasWorkerSection(found) {
		return found
	}
	if global := filepath.Join(GlobalConfigPath(), configFileName); hasWorkerSection(global) {
		return global
	}
	return found
}

func hasWorkerSection(path string) bool {
	raw, err := os.ReadFile(path)
	return err == nil && hasTOMLSection(string(raw), "worker")
}

// configArg is the --config a printed command needs to find configPath from
// any folder: its full path, or "" for the one in ~/.config/skopos, where
// the commands look by themselves.
func configArg(configPath string) string {
	global := filepath.Join(GlobalConfigPath(), configFileName)
	isGlobal := func(p string) bool {
		same, err := sameFile(global, p)
		return err == nil && same
	}
	if isGlobal(configPath) && isGlobal(findWorkerConfig(configFileName)) {
		return ""
	}
	if abs, err := filepath.Abs(configPath); err == nil {
		configPath = abs
	}
	return " --config " + shellWord(configPath)
}

// shellWord is s as one word of a command to paste: quoted when it holds
// anything but plain path characters.
func shellWord(s string) string {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:,@%", r)
	}
	if runtime.GOOS == "windows" {
		if strings.ContainsAny(s, " '&()") {
			return `"` + s + `"`
		}
		return s
	}
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool { return !plain(r) }) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// clientConfig is what a config's [client] section says.
type clientConfig = struct{ ServerURL, APIKey string }

// sameServer: two URLs of one server, a trailing slash aside.
func sameServer(a, b string) bool {
	trim := func(u string) string { return strings.TrimRight(strings.TrimSpace(u), "/") }
	return trim(a) == trim(b)
}

// workerKey is the key a worker uses with serverURL: the flag, the
// environment (the env file included), then [client].api_key. fileKeys are
// the variables the env file set.
//
// foreign: the key would be [client]'s, and [client] names another server,
// so it is this machine's agents' key for that one. `worker check` and
// `worker install` refuse that. A worker already running this way keeps its
// key (two URLs can lead to one server, and a worker that upgraded itself
// must come back), except when its env file has SKOPOS_API_KEY with no
// value, as init writes it: then key is "" and [client]'s is not sent.
func workerKey(flagVal, serverURL string, client clientConfig, fileKeys []string) (key string, foreign bool) {
	key = resolveClientSetting(flagVal, "SKOPOS_API_KEY", "", "")
	if key != "" || client.APIKey == "" || sameServer(serverURL, client.ServerURL) {
		return cmp.Or(key, client.APIKey), false
	}
	if slices.Contains(fileKeys, "SKOPOS_API_KEY") {
		return "", true
	}
	return client.APIKey, client.ServerURL != ""
}

// foreignKeyNote says whose key [client].api_key is, after "no key".
func foreignKeyNote(client clientConfig) string {
	return fmt.Sprintf("[client].api_key is this machine's key for %s, not for the worker's server", cmp.Or(client.ServerURL, "its agents' server"))
}

// shellEnv is the server and key exported in the shell a command runs in,
// read before the env file is loaded. A service never sees them.
type shellEnv struct{ server, key string }

func readShellEnv() shellEnv {
	return shellEnv{server: os.Getenv("SKOPOS_SERVER_URL"), key: os.Getenv("SKOPOS_API_KEY")}
}

// overrides compares the shell's server and key with the worker's own (its
// env file, then [client]) and returns the names of those that differ, and
// the worker's own server. The environment wins over the env file, so a
// worker started by hand in this shell is not the one the service runs.
// What the worker does not set itself is no override.
func (s shellEnv) overrides(envFile string, client clientConfig) (names []string, server string) {
	own := map[string]string{}
	if envFile != "" {
		vars, err := readEnvFile(envFile)
		if err != nil {
			return nil, ""
		}
		for _, kv := range vars {
			own[kv[0]] = cmp.Or(own[kv[0]], kv[1])
		}
	}
	server = cmp.Or(own["SKOPOS_SERVER_URL"], client.ServerURL)
	if s.server != "" && server != "" && !placeholderish(server) && !sameServer(s.server, server) {
		names = append(names, "SKOPOS_SERVER_URL")
	}
	key := own["SKOPOS_API_KEY"]
	if key == "" && sameServer(server, client.ServerURL) {
		key = client.APIKey
	}
	if s.key != "" && key != "" && !placeholderish(key) && s.key != key {
		names = append(names, "SKOPOS_API_KEY")
	}
	return names, server
}

// withoutShellEnv is a command run without the named variables.
func withoutShellEnv(names []string, command string) string {
	out := "env"
	for _, n := range names {
		out += " -u " + n
	}
	return out + " " + command
}

// shellNote tells someone at a terminal that the command uses this shell's
// server or key, not the worker's own ("" when it does not). server and key
// are the ones in use: a flag wins over both and needs no note.
func (s shellEnv) shellNote(envFile string, client clientConfig, server, key, command string) string {
	names, own := s.overrides(envFile, client)
	names = slices.DeleteFunc(names, func(n string) bool {
		return n == "SKOPOS_SERVER_URL" && server != s.server || n == "SKOPOS_API_KEY" && key != s.key
	})
	if len(names) == 0 {
		return ""
	}
	what := "the worker's own key is not used"
	if slices.Contains(names, "SKOPOS_SERVER_URL") {
		what = fmt.Sprintf("this command uses %s, and the worker's own server is %s", server, own)
	}
	return fmt.Sprintf("this shell sets %s to another value than the worker's own, and that wins: %s. To run with the worker's own: %s",
		strings.Join(names, " and "), what, withoutShellEnv(names, command))
}

// exitError is an error with an exit code of its own.
type exitError struct {
	error
	code int
}

func (e exitError) Unwrap() error { return e.error }

// exitHeld: `worker check` found nothing wrong in the config, but work the
// worker would hold back. install.sh tells it from a config to fix (1).
const exitHeld = 3

// ExitCode is the process's exit code for a command's error.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var e exitError
	if errors.As(err, &e) {
		return e.code
	}
	return 1
}
