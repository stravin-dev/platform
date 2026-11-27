package main

import (
	"flag"
	"fmt"
	"os"
)

const version = "0.1.0-dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "stravin-runner: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "local" {
		fs := flag.NewFlagSet("local", flag.ContinueOnError)
		workflow := fs.String("workflow", "", "path to workflow file under .stravin/workflows/")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		fmt.Printf("stravin-runner local stub (workflow=%q): Wave 3 runner runtime pending #14\n", *workflow)
		return nil
	}

	fs := flag.NewFlagSet("stravin-runner", flag.ContinueOnError)
	showVersion := fs.Bool("version", false, "print runner version and exit")
	jitToken := fs.String("jit-token", "", "single-use JIT runner registration token")
	ephemeral := fs.Bool("ephemeral", true, "exit after executing a single leased job")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *showVersion {
		fmt.Printf("stravin-runner %s\n", version)
		return nil
	}

	if *jitToken != "" {
		fmt.Printf("stravin-runner stub (ephemeral=%v): JIT lease claim pending #14\n", *ephemeral)
		return nil
	}

	fmt.Printf("stravin-runner %s (use --version, local, or --jit-token)\n", version)
	return nil
}
