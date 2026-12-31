package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

type Config struct {
	Database struct {
		DSN string `json:"dsn"`
	} `json:"database"`
	Jobs struct {
		Schema string `json:"schema"`
	} `json:"jobs"`
}

func loadConfig(path string) (*Config, error) {
	contents, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return nil, err
	}
	var config Config
	if err := json.Unmarshal(contents, &config); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if config.Database.DSN == "" || config.Jobs.Schema == "" {
		return nil, errors.New("config needs database.dsn and jobs.schema")
	}
	return &config, nil
}
