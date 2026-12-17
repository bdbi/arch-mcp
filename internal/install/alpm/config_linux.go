//go:build linux && libalpm

package alpm

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

type setting struct{ key, value string }

type repository struct {
	name     string
	settings []setting
}

type configuration struct {
	options []setting
	repos   []repository
}

func parseConfiguration(data []byte) (configuration, error) {
	var config configuration
	var section string
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line[1 : len(line)-1]
			if isOfficial(section) {
				config.repos = append(config.repos, repository{name: section})
			}
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		entry := setting{strings.TrimSpace(key), strings.TrimSpace(value)}
		switch {
		case section == "options":
			config.options = append(config.options, entry)
		case isOfficial(section):
			index := len(config.repos) - 1
			config.repos[index].settings = append(config.repos[index].settings, entry)
		case section == "":
			return configuration{}, errors.New("invalid pacman configuration")
		}
	}
	if config.root() == "" || config.dbPath() == "" || len(config.repos) == 0 {
		return configuration{}, errors.New("pacman configuration has no root, database, or official repositories")
	}
	return config, nil
}

func (config configuration) root() string   { return readSetting(config.options, "RootDir") }
func (config configuration) dbPath() string { return readSetting(config.options, "DBPath") }

func readSetting(settings []setting, key string) string {
	for _, entry := range slices.Backward(settings) {
		if entry.key == key {
			return entry.value
		}
	}
	return ""
}

func isOfficial(name string) bool {
	base := strings.TrimSuffix(strings.TrimSuffix(name, "-testing"), "-staging")
	return slices.Contains([]string{"core", "extra", "multilib"}, base) &&
		(name == base || name == base+"-testing" || name == base+"-staging")
}

// libalpm uses the same four signature flags for packages and databases, at different offsets.
func signatureLevel(settings []setting, defaults int) (int, error) {
	level, err := signatureFlags(settings, "SigLevel", defaults)
	if err != nil {
		return 0, err
	}
	if level&15 != 1 {
		return 0, errors.New("installation requires trusted package signatures")
	}
	return level, nil
}

func signatureFlags(settings []setting, key string, defaults int) (int, error) {
	level := defaults
	for _, entry := range settings {
		if entry.key != key {
			continue
		}
		offset := 0
		value := strings.TrimPrefix(entry.value, "Package")
		if strings.HasPrefix(value, "Database") {
			offset = 10
			value = strings.TrimPrefix(value, "Database")
		} else if value == entry.value {
			return 0, fmt.Errorf("unsupported pacman signature setting %q", entry.value)
		}
		switch value {
		case "Required":
			level |= 1 << offset
			level &^= 2 << offset
		case "Optional":
			level |= 3 << offset
		case "Never":
			level &^= 1 << offset
		case "TrustedOnly":
			level &^= 12 << offset
		case "TrustAll":
			level |= 12 << offset
		default:
			return 0, fmt.Errorf("unsupported pacman signature setting %q", entry.value)
		}
	}
	return level, nil
}
