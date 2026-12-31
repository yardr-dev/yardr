package stream_test

import (
	"os"

	"yardr.dev/yardr/internal/cli"
	"yardr.dev/yardr/internal/runner/stream"
)

func init() {
	stream.Yardr = func(args []string) int {
		os.Args = append(os.Args[:1:1], args...)
		return cli.Execute()
	}
}
