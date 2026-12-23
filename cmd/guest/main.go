// guest is the static helper placed inside every sandbox.
package main

import (
	"os"

	"github.com/Wauplin/sandbox-server-v2/internal/guest"
)

func main() { guest.Main(os.Args[1:]) }
