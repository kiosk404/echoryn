package options

import (
	genericoptions "github.com/kiosk404/echoryn/internal/pkg/options"
	"github.com/kiosk404/echoryn/internal/pkg/server"
	"github.com/kiosk404/echoryn/pkg/utils/cliflag"
	"github.com/kiosk404/echoryn/pkg/utils/json"
)

type Options struct {
	GRPCOptions             *genericoptions.GRPCOptions      `json:"grpc"     mapstructure:"grpc"`
	GenericServerRunOptions *genericoptions.ServerRunOptions `json:"serving"  mapstructure:"serving"`
	ModelOptions            *genericoptions.ModelOptions     `json:"models"   mapstructure:"models"`
	PluginOptions           *genericoptions.PluginsOptions   `json:"plugins"  mapstructure:"plugins"`
	MCPOptions              *MCPOptions                      `json:"mcp"      mapstructure:"mcp"`
	GolemOptions            *GolemOptions                    `json:"golem"    mapstructure:"golem"`

	// DataDir specifies a custom data directory for all Echoryn state,
	// When set, the state directory becomes <data-dir>/.echoryn instead of ~/.echoryn.
	DataDir string `json:"data-dir" mapstructure:"data-dir"`

	// Profile selects the manifest profile under <ConfigDir>/profiles/<profile>.yaml.
	Profile string `json:"profile" mapstructure:"profile"`
	// ConfigDir is the directory containing base.yaml, profiles/, patches/.
	ConfigDir string `json:"config-dir" mapstructure:"config-dir"`
	// DumpConfig prints the resolved plugin tree and exits without booting.
	DumpConfig bool `json:"dump-config" mapstructure:"dump-config"`
	// ReplayFile replays a sessionlog JSONL file and exits without booting.
	ReplayFile string `json:"replay" mapstructure:"replay"`
}

func (o *Options) Flags() (fss cliflag.NamedFlagSets) {
	o.GRPCOptions.AddFlags(fss.FlagSet("grpc"))
	o.GenericServerRunOptions.AddFlags(fss.FlagSet("generic"))
	o.ModelOptions.AddFlags(fss.FlagSet("models"))
	o.PluginOptions.AddFlags(fss.FlagSet("plugins"))
	o.MCPOptions.AddFlags(fss.FlagSet("mcp"))

	gfs := fss.FlagSet("golem")
	gfs.BoolVar(&o.GolemOptions.DevMode, "golem.dev-mode", o.GolemOptions.DevMode,
		"Enabled local dev mode: loopback (127.0.0.1 / ::1) Golem nodes can register without a join token.")
	fs := fss.FlagSet("global")
	fs.StringVar(&o.DataDir, "data-dir", o.DataDir,
		"Custom data directory for Echoryn state, When set,"+
			"the state directory becomes <data-dir>/.echoryn instead of ~/.echoryn.")
	fs.StringVar(&o.Profile, "profile", o.Profile,
		"Manifest profile to load from <config-dir>/profiles/<profile>.yaml.")
	fs.StringVar(&o.ConfigDir, "config-dir", o.ConfigDir,
		"Manifest directory (default: $ECHORYN_CONFIG_DIR, then <exe>/conf, then ./conf).")
	fs.BoolVar(&o.DumpConfig, "dump-config", o.DumpConfig,
		"Print the resolved plugin tree and exit.")
	fs.StringVar(&o.ReplayFile, "replay", o.ReplayFile,
		"Replay a sessionlog JSONL file (derived messages) and exit.")
	return fss
}

func NewOptions() *Options {
	return &Options{
		GRPCOptions:             genericoptions.NewGRPCOptions(),
		GenericServerRunOptions: genericoptions.NewServerRunOptions(),
		ModelOptions:            genericoptions.NewModelOptions(),
		PluginOptions:           genericoptions.NewPluginsOptions(),
		MCPOptions:              NewMCPOptions(),
		GolemOptions:            &GolemOptions{DevMode: false},
		Profile:                 "default",
		ConfigDir:               "",
	}
}

// ApplyTo applies the run options to the method receiver and returns self.
func (o *Options) ApplyTo(c *server.Config) error {
	return nil
}

func (o *Options) String() string {
	data, _ := json.Marshal(o)

	return string(data)
}

// Complete set default Options.
func (o *Options) Complete() error {
	return nil
}
