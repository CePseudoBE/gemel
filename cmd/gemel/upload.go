package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/CePseudoBE/gemel"
)

// expandAssets resolves the folder from the config file and the S3 keys from the environment.
func expandAssets(assets *gemel.Assets, configPath string, lookupEnv func(string) (string, bool)) (err error) {
	if assets == nil {
		return nil
	}
	if assets.Folder != "" {
		assets.Folder = besideConfig(configPath, assets.Folder)
	}
	if assets.S3 == nil {
		return nil
	}
	for _, setting := range []*string{&assets.S3.AccessKey, &assets.S3.SecretKey} {
		if *setting, err = expandSetting(*setting, lookupEnv); err != nil {
			return fmt.Errorf("assets: s3 keys: %w", err)
		}
	}
	return nil
}

// upload stores a 3D file where the config keeps its assets, without starting Gemel.
func upload(ctx context.Context, args []string, stdout io.Writer, lookupEnv func(string) (string, bool)) (err error) {
	flags := flag.NewFlagSet("gemel upload", flag.ContinueOnError)
	configPath := flags.String("config", "gemel.yaml", "path to the YAML config file")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parse flags: %w", err)
	}
	if flags.NArg() != 2 {
		return errors.New("usage: gemel upload [-config gemel.yaml] <asset name> <file>")
	}
	configFile, err := os.Open(filepath.Clean(*configPath))
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	defer configFile.Close()
	cfg, err := parseConfig(configFile)
	if err != nil {
		return fmt.Errorf("load config %s: %w", *configPath, err)
	}
	if cfg.Gemel.Assets == nil {
		return fmt.Errorf("%w: %s has no assets", gemel.ErrInvalidConfig, *configPath)
	}
	if err := expandAssets(cfg.Gemel.Assets, *configPath, lookupEnv); err != nil {
		return fmt.Errorf("load config %s: %w", *configPath, err)
	}
	content, err := os.Open(filepath.Clean(flags.Arg(1)))
	if err != nil {
		return fmt.Errorf("upload: %w", err)
	}
	defer content.Close()
	if err := gemel.Upload(ctx, *cfg.Gemel.Assets, flags.Arg(0), content); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "uploaded %s\n", flags.Arg(0))
	return err
}
