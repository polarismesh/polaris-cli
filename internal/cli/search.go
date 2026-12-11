package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/polarismesh/polaris-cli/internal/config"
	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/registry"
)

const (
	coreSearchDefaultLimit = 20
	coreSearchMaxLimit     = 100
	coreSearchDescWidth    = 60
)

// coreSearchSort 把 --sort 取值映射为服务端 order_by。
var coreSearchSort = map[string]string{
	"downloads": "download_count",
	"updated":   "mtime",
}

type coreSearchOptions struct {
	tag    string
	limit  int
	offset int
	sort   string
	order  string
}

func newSearchCmd(app *App) *cobra.Command {
	o := &coreSearchOptions{}
	cmd := &cobra.Command{
		Use:   "search [keyword]",
		Short: "Search published skills in the registry",
		Example: `  polaris-cli search pdf
  polaris-cli search --tag office --sort downloads --limit 10
  polaris-cli search pdf --json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			keyword := ""
			if len(args) == 1 {
				keyword = strings.TrimSpace(args[0])
			}
			return coreRunSearch(app, keyword, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.tag, "tag", "", "only skills with this tag")
	f.IntVar(&o.limit, "limit", coreSearchDefaultLimit, "maximum number of results (1-100)")
	f.IntVar(&o.offset, "offset", 0, "number of results to skip")
	f.StringVar(&o.sort, "sort", "", "sort by: downloads | updated (default: server order)")
	f.StringVar(&o.order, "order", "", "sort order: desc | asc")
	return cmd
}

func coreRunSearch(app *App, keyword string, o *coreSearchOptions) error {
	if o.limit < 1 || o.limit > coreSearchMaxLimit {
		return errs.New(errs.CodeInvalidArgument, "--limit must be between 1 and %d, got %d", coreSearchMaxLimit, o.limit)
	}
	if o.offset < 0 {
		return errs.New(errs.CodeInvalidArgument, "--offset must not be negative, got %d", o.offset)
	}
	orderBy := ""
	if o.sort != "" {
		var ok bool
		if orderBy, ok = coreSearchSort[strings.ToLower(o.sort)]; !ok {
			return errs.New(errs.CodeInvalidArgument, "invalid --sort %q", o.sort).WithHint("use --sort downloads or --sort updated")
		}
	}
	order := strings.ToLower(o.order)
	if order != "" && order != "desc" && order != "asc" {
		return errs.New(errs.CodeInvalidArgument, "invalid --order %q", o.order).WithHint("use --order desc or --order asc")
	}

	cfg, err := app.LoadConfig(config.Overrides{})
	if err != nil {
		return err
	}
	if err := coreRequireLogin(cfg); err != nil {
		return err
	}
	if err := registry.ValidateSegment("namespace", cfg.Namespace); err != nil {
		return err
	}

	client, err := coreOpenRegistry(app, cfg)
	if err != nil {
		return err
	}
	defer client.Close()
	res, err := client.Search(registry.SearchRequest{
		Namespace: cfg.Namespace,
		Keyword:   keyword,
		Tag:       o.tag,
		OrderBy:   orderBy,
		OrderType: order,
		Offset:    uint32(o.offset),
		Limit:     uint32(o.limit),
	})
	if err != nil {
		return err
	}
	if res == nil {
		res = &registry.SearchResult{}
	}
	if res.Items == nil {
		res.Items = []registry.SkillSummary{}
	}
	return app.Printer().Success("search", res, func(w io.Writer) {
		coreWriteSearchTable(w, res, o.offset)
	})
}

func coreWriteSearchTable(w io.Writer, res *registry.SearchResult, offset int) {
	if len(res.Items) == 0 {
		fmt.Fprintln(w, "No skills found.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tVERSION\tDOWNLOADS\tDESCRIPTION")
	for _, it := range res.Items {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\n", coreTruncate(it.Name, 80), coreTruncate(it.ActiveVersion, 40),
			it.DownloadCount, coreTruncate(it.Description, coreSearchDescWidth))
	}
	_ = tw.Flush()
	total := int(res.Total)
	end := offset + len(res.Items)
	if total < end {
		total = end
	}
	fmt.Fprintf(w, "Showing %d-%d of %d\n", offset+1, end, total)
}
