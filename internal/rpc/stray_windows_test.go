package rpc

import "testing"

const strayEnv = "RPC_TEST_STRAY"

func stray(string) {}

func testStrayCallers(t *testing.T) {
	t.Skip("it runs a caller under script(1), in a terminal that caller leaves")
}
