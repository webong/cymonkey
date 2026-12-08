// Test transport for a persistent, granted Board session. The browser harness
// forwards pulse actions over stdio so no device endpoint is exposed to pages.
package main

import (
	"bufio"
	"context"
	"cymonkey/src/board/config"
	"encoding/json"
	"jangolova/devicekit"
	"log"
	"os"
	"strings"
)

func main() {
	ctx := context.Background()
	providers, err := config.Load(strings.NewReader(`{"devices":[{"id":"test","hapticSimulator":{"maxIntensity":0.5}}]}`))
	if err != nil {
		log.Fatal(err)
	}
	registry, err := devicekit.NewRegistry(providers...)
	if err != nil {
		log.Fatal(err)
	}
	session, err := registry.Open(ctx, devicekit.OpenRequest{ProviderID: "test", DeviceID: "simulator", Grant: devicekit.Grant{Capabilities: []devicekit.Capability{devicekit.HapticPulse, devicekit.HapticStatus}}})
	if err != nil {
		log.Fatal(err)
	}
	defer session.Close(ctx)
	scanner := bufio.NewScanner(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var a devicekit.Action
		if err := json.Unmarshal(scanner.Bytes(), &a); err != nil {
			log.Fatal(err)
		}
		result, err := session.Invoke(ctx, a)
		if err != nil {
			log.Fatal(err)
		}
		if err = out.Encode(result.Output); err != nil {
			log.Fatal(err)
		}
	}
	if err = scanner.Err(); err != nil {
		log.Fatal(err)
	}
}
