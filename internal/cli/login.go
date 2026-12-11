package cli

import (
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/polarismesh/polaris-cli/internal/config"
	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/registry"
)

// coreMaxTokenBytes 限制 --token-stdin 读取的最大字节数。
const coreMaxTokenBytes = 64 * 1024

type coreLoginOptions struct {
	server       string
	skillAddr    string
	discoverAddr string
	tokenStdin   bool
	skipVerify   bool
}

// coreLoginData 是 login 的 --json data。不包含 token。
type coreLoginData struct {
	SkillAddress    string `json:"skillAddress"`
	DiscoverAddress string `json:"discoverAddress"`
	Namespace       string `json:"namespace"`
	ConfigPath      string `json:"configPath"`
	Verified        bool   `json:"verified"`
}

func newLoginCmd(app *App) *cobra.Command {
	o := &coreLoginOptions{}
	cmd := &cobra.Command{
		Use:   "login --server <host[:port]> [--token-stdin]",
		Short: "Save the Polaris server address and token (verified unless --skip-verify)",
		Long: `Save the Polaris Skill server address and a Polaris token to the local config.

The token is read, in order, from --token-stdin, the POLARIS_CLI_TOKEN environment
variable, or an interactive hidden prompt. It is never accepted as a flag.

  --server host        uses host:8094 (skill) and host:8091 (discover)
  --server host:port   uses host:port as the skill address and host:8091 as discover

Without --server/--skill-addr/--discover-addr the addresses from
POLARIS_CLI_SKILL_ADDR/POLARIS_CLI_DISCOVER_ADDR or the existing config are reused.`,
		Example: `  echo "$POLARIS_TOKEN" | polaris-cli login --server polaris.example.com --token-stdin
  polaris-cli login --server polaris.example.com`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return coreRunLogin(app, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.server, "server", "", "Polaris host or host:port of the Skill service (discover defaults to host:8091)")
	f.StringVar(&o.skillAddr, "skill-addr", "", "override the Skill gRPC address (host:port)")
	f.StringVar(&o.discoverAddr, "discover-addr", "", "override the Polaris discover gRPC address (host:port)")
	f.BoolVar(&o.tokenStdin, "token-stdin", false, "read the token from stdin")
	f.BoolVar(&o.skipVerify, "skip-verify", false, "save without verifying the token against the server")
	return cmd
}

func coreRunLogin(app *App, o *coreLoginOptions) error {
	home, err := app.HomeDir()
	if err != nil {
		return err
	}
	file, err := config.Load(home)
	if err != nil {
		return err
	}

	// 地址：--skill-addr/--discover-addr > --server > 环境变量 > 配置文件
	skill := coreFirstNonEmpty(os.Getenv(config.EnvSkillAddr), file.SkillAddress)
	discover := coreFirstNonEmpty(os.Getenv(config.EnvDiscoverAddr), file.DiscoverAddress)
	if o.server != "" {
		if skill, discover, err = coreParseServer(o.server); err != nil {
			return err
		}
	}
	if o.skillAddr != "" {
		if skill, err = coreParseHostPort("--skill-addr", o.skillAddr); err != nil {
			return err
		}
	}
	if o.discoverAddr != "" {
		if discover, err = coreParseHostPort("--discover-addr", o.discoverAddr); err != nil {
			return err
		}
	}
	if skill == "" || discover == "" {
		return errs.New(errs.CodeInvalidArgument, "server address is required").
			WithHint("run 'polaris-cli login --server <host[:port]>'")
	}

	namespace := strings.TrimSpace(app.Globals.Namespace)
	if namespace != "" {
		if err := registry.ValidateSegment("namespace", namespace); err != nil {
			return err
		}
	}

	token, err := coreReadToken(app, o.tokenStdin)
	if err != nil {
		return err
	}

	next := *file
	next.Version = config.FileVersion
	next.SkillAddress = skill
	next.DiscoverAddress = discover
	next.Token = token
	switch {
	case namespace != "":
		next.Namespace = namespace
	case next.Namespace == "":
		next.Namespace = config.DefaultNamespace
	}

	// 用即将保存的配置解析（POLARIS_CLI_NAMESPACE 仍可覆盖 namespace），地址与 token 强制使用本次的值。
	cfg, err := config.Resolve(home, &next, config.Overrides{SkillAddress: skill, DiscoverAddress: discover, Namespace: namespace})
	if err != nil {
		return err
	}
	cfg.Token = token
	cfg.LoggedIn = true
	if err := registry.ValidateSegment("namespace", cfg.Namespace); err != nil {
		return err
	}

	verified := false
	if !o.skipVerify {
		client, err := coreOpenRegistry(app, cfg)
		if err != nil {
			return err
		}
		err = client.Ping(cfg.Namespace)
		client.Close()
		if err != nil {
			return err
		}
		verified = true
	}

	if err := config.Save(home, &next); err != nil {
		return err
	}

	data := coreLoginData{
		SkillAddress:    skill,
		DiscoverAddress: discover,
		Namespace:       cfg.Namespace,
		ConfigPath:      cfg.ConfigPath,
		Verified:        verified,
	}
	return app.Printer().Success("login", data, func(w io.Writer) {
		if verified {
			fmt.Fprintln(w, "Login succeeded.")
		} else {
			fmt.Fprintln(w, "Saved credentials without verification (--skip-verify).")
		}
		fmt.Fprintf(w, "  skill address:    %s\n", skill)
		fmt.Fprintf(w, "  discover address: %s\n", discover)
		fmt.Fprintf(w, "  namespace:        %s\n", cfg.Namespace)
		fmt.Fprintf(w, "  token:            %s\n", coreMaskToken(token))
		fmt.Fprintf(w, "  config:           %s\n", cfg.ConfigPath)
	})
}

// coreReadToken 按 --token-stdin > POLARIS_CLI_TOKEN > 交互式隐藏输入 的顺序取 token。
// 非交互且无其它来源时报 INVALID_ARGUMENT，绝不阻塞等待输入。
func coreReadToken(app *App, fromStdin bool) (string, error) {
	var token string
	switch {
	case fromStdin:
		if app.Stdin == nil {
			return "", errs.New(errs.CodeInvalidArgument, "stdin is not available for --token-stdin")
		}
		b, err := io.ReadAll(io.LimitReader(app.Stdin, coreMaxTokenBytes+1))
		if err != nil {
			return "", errs.Wrap(errs.CodeInvalidArgument, err, "read token from stdin")
		}
		if len(b) > coreMaxTokenBytes {
			return "", errs.New(errs.CodeInvalidArgument, "token from stdin is too large")
		}
		token = strings.TrimSpace(string(b))
	case strings.TrimSpace(os.Getenv(config.EnvToken)) != "":
		token = strings.TrimSpace(os.Getenv(config.EnvToken))
	case app.Interactive() && app.ReadPassword != nil:
		fmt.Fprint(app.Stderr, "Polaris token: ")
		t, err := app.ReadPassword()
		fmt.Fprintln(app.Stderr)
		if err != nil {
			return "", errs.Wrap(errs.CodeInvalidArgument, err, "read token")
		}
		token = strings.TrimSpace(t)
	default:
		return "", errs.New(errs.CodeInvalidArgument, "no token provided and input is not interactive").
			WithHint("pipe the token with --token-stdin (echo \"$TOKEN\" | polaris-cli login --server <host> --token-stdin) or set " + config.EnvToken)
	}
	if token == "" {
		return "", errs.New(errs.CodeInvalidArgument, "token must not be empty").
			WithHint("provide a Polaris token via --token-stdin or " + config.EnvToken)
	}
	for _, r := range token {
		if r < 0x21 || r > 0x7e {
			return "", errs.New(errs.CodeInvalidArgument, "token contains whitespace or non-printable characters")
		}
	}
	return token, nil
}

// coreParseServer 解析 --server：host → host:8094 / host:8091；host:port → host:port / host:8091。
func coreParseServer(v string) (skill, discover string, err error) {
	v = strings.TrimSpace(v)
	invalid := errs.New(errs.CodeInvalidArgument, "invalid --server %q: expected host or host:port", v).
		WithHint("e.g. --server polaris.example.com or --server polaris.example.com:8094")
	if v == "" || strings.Contains(v, "://") || strings.ContainsAny(v, "/ \t") {
		return "", "", invalid
	}
	host, port, splitErr := net.SplitHostPort(v)
	if splitErr != nil {
		// 无端口：host 或 [ipv6]
		bracketed := strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]")
		host = strings.TrimSuffix(strings.TrimPrefix(v, "["), "]")
		if host == "" || strings.ContainsAny(host, "[]") || (strings.Contains(host, ":") && !bracketed) {
			return "", "", invalid
		}
		port = strconv.Itoa(config.DefaultSkillPort)
	} else if host == "" || !coreValidPort(port) {
		return "", "", invalid
	}
	return net.JoinHostPort(host, port), net.JoinHostPort(host, strconv.Itoa(config.DefaultDiscoverPort)), nil
}

// coreParseHostPort 校验 host:port 形式的地址。
func coreParseHostPort(flag, v string) (string, error) {
	v = strings.TrimSpace(v)
	host, port, err := net.SplitHostPort(v)
	if err != nil || host == "" || !coreValidPort(port) || strings.ContainsAny(v, "/ \t") {
		return "", errs.New(errs.CodeInvalidArgument, "invalid %s %q: expected host:port", flag, v)
	}
	return net.JoinHostPort(host, port), nil
}

func coreValidPort(p string) bool {
	n, err := strconv.Atoi(p)
	return err == nil && n > 0 && n <= 65535
}

func coreFirstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
