package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gosuri/uitable"
	"github.com/kiosk404/echoryn/pkg/utils/homedir"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

const configFlagName = "config"

// configDirEnv mirrors internal/hivemind/config.ConfigDirEnv so the JSON config
// loader and the manifest loader agree on the config directory.
const configDirEnv = "ECHORYN_CONFIG_DIR"

var cfgFile string

// nolint: gochecknoinits
func init() {
	pflag.StringVarP(&cfgFile, "config", "c", cfgFile, "Read configuration from specified `FILE`, "+
		"support JSON, TOML, YAML, HCL, or Java properties formats.")
}

// addConfigFlag adds flags for a specific server to the specified FlagSet
// object.
func addConfigFlag(basename string, fs *pflag.FlagSet) {
	fs.AddFlag(pflag.Lookup(configFlagName))

	viper.AutomaticEnv()
	viper.SetEnvPrefix(strings.Replace(strings.ToUpper(basename), "-", "_", -1))
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))

	cobra.OnInitialize(func() {
		if cfgFile != "" {
			viper.SetConfigFile(cfgFile)
		} else {
			// Config file search order:
			// 0. --config-dir / $ECHORYN_CONFIG_DIR (highest priority)
			// 1. <exe-dir>/conf, <exe-dir>/../conf (deployment, CWD-independent)
			// 2. <data-dir>/.echoryn  (if --data-dir is set)
			// 3. ~/.echoryn           (default state directory)
			// 4. ./conf               (project conf directory)
			// 5. /etc/echoryn         (system-wide)

			// 0. Explicit config dir: the single knob shared with the manifest.
			configDir, _ := fs.GetString("config-dir")
			if configDir == "" {
				configDir = os.Getenv(configDirEnv)
			}
			if configDir != "" {
				if abs, err := filepath.Abs(configDir); err == nil {
					configDir = abs
				}
				viper.AddConfigPath(configDir)
			} else if exe, err := os.Executable(); err == nil {
				// 1. Executable-relative conf so the binary starts from any CWD.
				exeDir := filepath.Dir(exe)
				viper.AddConfigPath(filepath.Join(exeDir, "conf"))
				viper.AddConfigPath(filepath.Join(exeDir, "..", "conf"))
			}

			// Read --data-dir from parsed flags (available in OnInitialize)
			dataDir, _ := fs.GetString("data-dir")
			if dataDir != "" {
				if abs, err := filepath.Abs(dataDir); err == nil {
					dataDir = abs
				}
				viper.AddConfigPath(filepath.Join(dataDir, ".echoryn"))
			}

			// Default state directory ~/.echoryn/
			viper.AddConfigPath(filepath.Join(homedir.HomeDir(), ".echoryn"))

			// Project conf directory and system-wide
			viper.AddConfigPath(filepath.Join("./conf"))
			// 添加配置文件搜索路径
			if names := strings.Split(basename, "-"); len(names) > 1 {
				viper.AddConfigPath(filepath.Join("/etc", names[0]))
			}

			viper.SetConfigName(basename)
		}

		if err := viper.ReadInConfig(); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "Error: failed to read configuration file(%s): %v\n", cfgFile, err)
			os.Exit(1)
		}
	})
}

func printConfig() {
	if keys := viper.AllKeys(); len(keys) > 0 {
		fmt.Printf("%v Configuration items:\n", progressMessage)
		table := uitable.New()
		table.Separator = " "
		table.MaxColWidth = 80
		table.RightAlign(0)
		for _, k := range keys {
			table.AddRow(fmt.Sprintf("%s:", k), viper.Get(k))
		}
		fmt.Printf("%v", table)
	}
}

/*
// loadConfig reads in config file and ENV variables if set.
func loadConfig(cfg string, defaultName string) {
	if cfg != "" {
		viper.SetConfigFile(cfg)
	} else {
		viper.AddConfigPath(".")
		viper.AddConfigPath(filepath.Join(homedir.HomeDir(), RecommendedHomeDir))
		viper.SetConfigName(defaultName)
	}

	// Use config file from the flag.
	viper.SetConfigType("yaml")              // set the type of the configuration to yaml.
	viper.AutomaticEnv()                     // read in environment variables that match.
	viper.SetEnvPrefix(RecommendedEnvPrefix) // set ENVIRONMENT variables prefix to IAM.
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))

	// If a config file is found, read it in.
	if err := viper.ReadInConfig(); err != nil {
		log.Warnf("WARNING: viper failed to discover and load the configuration file: %s", err.Error())
	}
}
*/
