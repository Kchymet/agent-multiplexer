// Package envcompat implements Gwyn's environment compatibility contract.
// GWYN_X wins over AMUX_X, including explicitly empty values.
package envcompat

import (
	"os"
	"strings"
)

// Legacy canonicalizes a setting name for policy checks and removal.
func Legacy(key string) string {
	if strings.HasPrefix(key, "GWYN_") {
		return "AMUX_" + strings.TrimPrefix(key, "GWYN_")
	}
	return key
}
func modern(key string) string {
	key = Legacy(key)
	if strings.HasPrefix(key, "AMUX_") {
		return "GWYN_" + strings.TrimPrefix(key, "AMUX_")
	}
	return key
}
func LookupWith(lookup func(string) (string, bool), key string) (string, bool) {
	if modern(key) == Legacy(key) {
		return lookup(key)
	}
	if v, ok := lookup(modern(key)); ok {
		return v, true
	}
	return lookup(Legacy(key))
}
func LookupEnv(key string) (string, bool) { return LookupWith(os.LookupEnv, key) }
func Environ() []string                   { return Merge(os.Environ()) }
func Getenv(key string) string            { v, _ := LookupEnv(key); return v }
func Unsetenv(key string) error {
	if err := os.Unsetenv(modern(key)); err != nil {
		return err
	}
	return os.Unsetenv(Legacy(key))
}

// Merge normalizes each layer separately, then applies overlays. An explicit
// child setting overrides both inherited aliases, even when empty.
// Within one layer GWYN wins, independent of entry order.
func Merge(layers ...[]string) []string {
	values := map[string]string{}
	var order []string
	for _, layer := range layers {
		raw := map[string]string{}
		var keys []string
		for _, entry := range layer {
			k, v, ok := strings.Cut(entry, "=")
			if !ok {
				continue
			}
			if _, seen := raw[k]; !seen {
				keys = append(keys, k)
			}
			raw[k] = v
		}
		for _, k := range keys {
			key := Legacy(k)
			if _, seen := values[key]; !seen {
				order = append(order, key)
			}
			value := raw[k]
			if v, ok := raw[modern(key)]; ok {
				value = v
			}
			values[key] = value
		}
	}
	var out []string
	for _, k := range order {
		out = append(out, k+"="+values[k])
		if n := modern(k); n != k {
			out = append(out, n+"="+values[k])
		}
	}
	return out
}

// Remove strips both spellings of each setting.
func Remove(env []string, keys ...string) []string {
	var out []string
	for _, entry := range env {
		k, _, _ := strings.Cut(entry, "=")
		drop := false
		for _, key := range keys {
			if Legacy(k) == Legacy(key) {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, entry)
		}
	}
	return out
}
