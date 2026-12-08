package pusher

import (
	"crypto/rand"
	"fmt"
	"time"
)

// GenerateSocketID returns a new socket ID in the Pusher format (<number>.<number>)
func GenerateSocketID() string {
	import_time := time.Now().Unix()
	randomBytes := make([]byte, 4)
	rand.Read(randomBytes) // nolint:errcheck
	random_part := float64(uint32(randomBytes[0])<<24 + uint32(randomBytes[1])<<16 + uint32(randomBytes[2])<<8 + uint32(randomBytes[3]))
	random_part = random_part / (1 << 32) * 1000000

	return fmt.Sprintf("%d.%.0f", import_time, random_part)
}
