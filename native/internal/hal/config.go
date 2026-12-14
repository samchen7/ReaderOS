package hal

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// Config is a flat KEY=value file (shell compatible, so the install scripts
// can source the very same files).
type Config map[string]string

// LoadConfig reads the files in order; later files override earlier ones.
// Missing files are skipped.
func LoadConfig(paths ...string) Config {
	c := Config{}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			v = strings.TrimSpace(v)
			if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
				v = v[1 : len(v)-1]
			}
			c[strings.TrimSpace(k)] = v
		}
		f.Close()
	}
	return c
}

// Get returns a value or the default. The environment (READEROS_<KEY>) wins,
// which the tests use to redirect every path into a sandbox.
func (c Config) Get(key, def string) string {
	if v, ok := os.LookupEnv("READEROS_" + key); ok {
		return v
	}
	if v, ok := c[key]; ok && v != "" {
		return v
	}
	return def
}

// Int returns an integer value or the default.
func (c Config) Int(key string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(c.Get(key, ""))); err == nil {
		return n
	}
	return def
}

// Bool returns a boolean value or the default.
func (c Config) Bool(key string, def bool) bool {
	switch strings.ToLower(c.Get(key, "")) {
	case "1", "yes", "true", "on":
		return true
	case "0", "no", "false", "off":
		return false
	}
	return def
}
