package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func defaultEnvFile() (string, error) {
	base, found := os.LookupEnv("XDG_CONFIG_HOME")
	if !found {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "dataforseo-cli", "env"), nil
}

func readEnvFile(path string) (map[string]string, error) {
	contents, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	values := make(map[string]string)
	for line := range strings.SplitSeq(strings.TrimPrefix(string(contents), "\uFEFF"), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[0] == value[len(value)-1] {
			value = value[1 : len(value)-1]
		}
		values[strings.TrimSpace(key)] = value
	}
	return values, nil
}

func credentialValue(file map[string]string, keys ...string) string {
	for _, key := range keys {
		value, found := os.LookupEnv(key)
		if !found {
			value = file[key]
		}
		if value != "" {
			return value
		}
	}
	return ""
}

func credentials(path string) (username, password string, err error) {
	if path == "" {
		path, err = defaultEnvFile()
		if err != nil {
			return "", "", err
		}
	}
	values, err := readEnvFile(path)
	if err != nil {
		return "", "", err
	}
	username = credentialValue(values, "DATAFORSEO_USERNAME", "DATAFORSEO_API_LOGIN", "DATAFORSEO_LOGIN")
	password = credentialValue(values, "DATAFORSEO_PASSWORD", "DATAFORSEO_API_PASSWORD")
	if username == "" || password == "" {
		return "", "", errors.New("Missing DataForSEO credentials. Set DATAFORSEO_API_LOGIN and DATAFORSEO_API_PASSWORD in the environment or credential env file.")
	}
	return username, password, nil
}
