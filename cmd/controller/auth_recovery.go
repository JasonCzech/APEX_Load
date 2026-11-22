package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/api"
	"github.com/jasonczech/apexload/pkg/storage"
)

const maxRecoveryAuthSettingsBytes = 64 << 10

func runAuthRecovery(parent context.Context, args []string, output, flagOutput io.Writer) error {
	flags := flag.NewFlagSet("controller recover-auth", flag.ContinueOnError)
	flags.SetOutput(flagOutput)
	stopped := flags.Bool("controllers-stopped", false, "confirm public ingress is isolated and every controller replica is stopped")
	incident := flags.String("incident", "", "incident or change ticket identifier for the audit record")
	keyPath := flags.String("key-file", "", "new private file for the one-hour recovery key")
	settingsPath := flags.String("auth-settings", "", "optional JSON file containing the replacement auth section")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || !*stopped || *incident == "" || *keyPath == "" {
		return errors.New("recover-auth requires --controllers-stopped, --incident and --key-file")
	}
	if strings.TrimSpace(os.Getenv("APEXLOAD_STORE")) == "" {
		return errors.New("recover-auth requires an explicit APEXLOAD_STORE")
	}
	var replacement *api.AuthSettings
	if *settingsPath != "" {
		var err error
		replacement, err = readRecoveryAuthSettings(*settingsPath)
		if err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	store, err := storage.OpenEntraRecoveryStore(ctx, storage.StoreConfigFromEnv())
	if err != nil {
		return err
	}
	defer store.Close()

	var created os.FileInfo
	committed := false
	defer func() {
		if committed || created == nil {
			return
		}
		if current, err := os.Lstat(*keyPath); err == nil && os.SameFile(current, created) {
			_ = os.Remove(*keyPath)
		}
	}()
	writeKey := func(key string) error {
		file, err := storage.CreateOfflineRecoveryKeyFile(*keyPath)
		if err != nil {
			return fmt.Errorf("create private recovery key file: %w", err)
		}
		created, err = file.Stat()
		if err != nil {
			_ = file.Close()
			return fmt.Errorf("inspect private recovery key file: %w", err)
		}
		if _, err := fmt.Fprintln(file, key); err != nil {
			_ = file.Close()
			return fmt.Errorf("write private recovery key file: %w", err)
		}
		if err := file.Sync(); err != nil {
			_ = file.Close()
			return fmt.Errorf("sync private recovery key file: %w", err)
		}
		if err := file.Close(); err != nil {
			return fmt.Errorf("close private recovery key file: %w", err)
		}
		if err := storage.SyncOfflineRecoveryKeyDirectory(filepath.Dir(*keyPath)); err != nil {
			return fmt.Errorf("sync private recovery key directory: %w", err)
		}
		return nil
	}
	result, err := api.RecoverEntraAuthOffline(ctx, store, *incident, replacement, writeKey)
	if err != nil {
		if errors.Is(err, storage.ErrEntraRecoveryCommitUncertain) {
			committed = true
			return errors.New("could not confirm the recovery commit; the private key file was retained for verification")
		}
		return err
	}
	committed = true
	_, err = fmt.Fprintf(output, "Recovery account %s expires at %s. Auth generation is %d. Key written to the requested file.\n",
		result.AccountID, result.ExpiresAt.Format(time.RFC3339), result.Generation)
	return err
}

func readRecoveryAuthSettings(path string) (*api.AuthSettings, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("--auth-settings must point to a regular JSON file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open recovery auth settings: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxRecoveryAuthSettingsBytes+1))
	if err != nil || len(data) > maxRecoveryAuthSettingsBytes {
		return nil, errors.New("could not read recovery auth settings within 64 KiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var settings *api.AuthSettings
	if err := decoder.Decode(&settings); err != nil || settings == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("--auth-settings must contain exactly one auth object with recognized fields")
	}
	return settings, nil
}
