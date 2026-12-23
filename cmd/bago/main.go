package main

import (
	"fmt"
	"os"

	"github.com/dexnore/bago/pkg/bakego"
	"github.com/spf13/cobra"
)

func main() {
	cmd := &cobra.Command{
		Use:   "bago [OPTIONS] [TARGET...]",
		Short: "Programmable docker buildx bake in Go using BuildKit LLB",
		RunE: func(cmd *cobra.Command, args []string) error {
			bctx := bakego.NewContext(cmd.Context())
			resolved, err := bctx.Resolve(args, nil, nil)
			if err != nil {
				return err
			}
			dt, err := resolved.MarshalJSON()
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(os.Stdout, string(dt))
			return err
		},
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	if err := cmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
