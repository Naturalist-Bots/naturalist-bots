// Command naturalist-bots runs the Naturalist Bots Discord bot.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Naturalist-Bots/naturalist-bots/internal/app"
	"github.com/Naturalist-Bots/naturalist-bots/internal/config"
	"github.com/Naturalist-Bots/naturalist-bots/internal/portable"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink/stdout"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
)

// Set by the release build.
var (
	version = "dev"
	commit  = "unknown"
)

const usage = `usage: naturalist-bots <command> [flags]

commands:
  run                         connect to Discord and poll forever
  poll-once [--dry-run]       poll once and exit (--dry-run prints instead of posting, writes nothing)
  import FILE [--dry-run] [--prune --yes]
                              upsert subscriptions from YAML
  export [--out FILE]         write subscriptions and allowlist as YAML
  version                     print the version

Every command accepts --config FILE (default: $NB_CONFIG, else built-in defaults + NB_* env vars).
`

// deps are swappable for tests.
type deps struct {
	sources  app.SourcesFunc
	liveSink func(ctx context.Context, a *app.App) (sink.Sink, func(), error)
	runBot   func(ctx context.Context, a *app.App, sources source.Registry) error
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, defaultDeps())
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, errOut io.Writer, d deps) int {
	if len(args) == 0 {
		fmt.Fprint(errOut, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	var err error
	switch cmd {
	case "version", "--version":
		fmt.Fprintf(out, "naturalist-bots %s (%s)\n", version, commit)
		return 0
	case "run":
		err = cmdRun(ctx, rest, errOut, d)
	case "poll-once":
		err = cmdPollOnce(ctx, rest, out, errOut, d)
	case "import":
		err = cmdImport(ctx, rest, out, errOut)
	case "export":
		err = cmdExport(ctx, rest, out, errOut)
	case "help", "-h", "--help":
		fmt.Fprint(out, usage)
		return 0
	default:
		fmt.Fprintf(errOut, "unknown command %q\n\n%s", cmd, usage)
		return 2
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	return 0
}

func newFlags(name string, errOut io.Writer) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	cfg := fs.String("config", os.Getenv("NB_CONFIG"), "config file")
	return fs, cfg
}

func loadApp(cfgPath string, errOut io.Writer, inMemory bool) (*app.App, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	return app.Open(cfg, app.NewLogger(cfg, errOut), inMemory)
}

func cmdRun(ctx context.Context, args []string, errOut io.Writer, d deps) error {
	fs, cfgPath := newFlags("run", errOut)
	if err := fs.Parse(args); err != nil {
		return err
	}
	a, err := loadApp(*cfgPath, errOut, false)
	if err != nil {
		return err
	}
	defer a.Close()
	sources, err := d.sources(ctx, a.Cfg, a.Secrets, a.Store, a.Log)
	if err != nil {
		return err
	}
	if d.runBot == nil {
		return errors.New("run is not available in this build")
	}
	return d.runBot(ctx, a, sources)
}

func cmdPollOnce(ctx context.Context, args []string, out, errOut io.Writer, d deps) error {
	fs, cfgPath := newFlags("poll-once", errOut)
	dry := fs.Bool("dry-run", false, "print messages instead of posting; write nothing")
	subsFile := fs.String("subscriptions", "", "with --dry-run: preview these subscriptions instead of the store's")
	types := fs.String("types", "", "comma-separated source types to poll (default all)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var typeList []string
	if *types != "" {
		typeList = strings.Split(*types, ",")
	}
	if *subsFile != "" && !*dry {
		return errors.New("--subscriptions requires --dry-run")
	}

	if *dry {
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			return err
		}
		log := app.NewLogger(cfg, errOut)
		dryApp, err := app.Open(cfg, log, true)
		if err != nil {
			return err
		}
		defer dryApp.Close()
		var file *portable.File
		if *subsFile != "" {
			f, err := readPortable(*subsFile)
			if err != nil {
				return err
			}
			file = &f
			if err := app.PrepareDryRun(ctx, nil, dryApp, file); err != nil {
				return err
			}
		} else {
			if _, statErr := os.Stat(cfg.Store.Path); statErr == nil {
				realApp, err := app.Open(cfg, log, false)
				if err != nil {
					return err
				}
				err = app.PrepareDryRun(ctx, realApp.Store, dryApp, nil)
				realApp.Close()
				if err != nil {
					return err
				}
			} else {
				fmt.Fprintf(errOut, "no store at %s and no --subscriptions file: nothing to poll\n", cfg.Store.Path)
			}
		}
		sources, err := d.sources(ctx, cfg, dryApp.Secrets, dryApp.Store, log)
		if err != nil {
			return err
		}
		e := dryApp.Engine(sources, stdout.New(out))
		e.Heartbeat = nil
		if err := e.SeedPreviewCursors(ctx); err != nil {
			return err
		}
		_, err = e.PollOnce(ctx, typeList...)
		return err
	}

	a, err := loadApp(*cfgPath, errOut, false)
	if err != nil {
		return err
	}
	defer a.Close()
	sources, err := d.sources(ctx, a.Cfg, a.Secrets, a.Store, a.Log)
	if err != nil {
		return err
	}
	if d.liveSink == nil {
		return errors.New("live posting is not available in this build; use --dry-run")
	}
	sk, closeSink, err := d.liveSink(ctx, a)
	if err != nil {
		return err
	}
	defer closeSink()
	_, err = a.Engine(sources, sk).PollOnce(ctx, typeList...)
	return err
}

func readPortable(path string) (portable.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return portable.File{}, err
	}
	defer f.Close()
	pf, err := portable.Read(f)
	if err != nil {
		return pf, fmt.Errorf("%s: %w", path, err)
	}
	if err := pf.Validate(validateQuery); err != nil {
		return pf, fmt.Errorf("%s: %w", path, err)
	}
	return pf, nil
}

func cmdImport(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs, cfgPath := newFlags("import", errOut)
	dry := fs.Bool("dry-run", false, "print the diff without writing")
	prune := fs.Bool("prune", false, "delete subscriptions missing from the file (requires --yes)")
	yes := fs.Bool("yes", false, "confirm --prune")
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: import FILE [--dry-run] [--prune --yes]")
	}
	f, err := readPortable(fs.Arg(0))
	if err != nil {
		return err
	}
	a, err := loadApp(*cfgPath, errOut, false)
	if err != nil {
		return err
	}
	defer a.Close()
	diff, err := portable.Plan(ctx, a.Subs, f, *prune)
	if err != nil {
		return err
	}
	printDiff(out, diff)
	if *dry {
		return nil
	}
	if *prune && !*yes {
		return errors.New("--prune deletes subscriptions; re-run with --yes after checking the diff above")
	}
	if diff.Empty() {
		return nil
	}
	if _, err := portable.Apply(ctx, a.Subs, f, *prune, "import"); err != nil {
		return err
	}
	fmt.Fprintln(out, "import applied; new subscriptions will be baselined before anything is posted")
	return nil
}

func printDiff(out io.Writer, d portable.Diff) {
	for _, c := range d.Changes {
		fmt.Fprintln(out, c.String())
	}
	fmt.Fprintf(out, "%d to change, %d unchanged", len(d.Changes), d.Unchanged)
	if d.Untouched > 0 {
		fmt.Fprintf(out, ", %d not in file (kept; use --prune to delete)", d.Untouched)
	}
	fmt.Fprintln(out)
}

func cmdExport(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs, cfgPath := newFlags("export", errOut)
	outPath := fs.String("out", "", "write to FILE instead of stdout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	a, err := loadApp(*cfgPath, errOut, false)
	if err != nil {
		return err
	}
	defer a.Close()
	w := out
	if *outPath != "" {
		f, err := os.Create(*outPath)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	return portable.Export(ctx, a.Subs, w)
}

// reorderFlags moves flags before positional args so "import FILE --dry-run" works.
func reorderFlags(args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if a == "--config" || a == "-config" {
				if i+1 < len(args) {
					flags = append(flags, args[i+1])
					i++
				}
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}
