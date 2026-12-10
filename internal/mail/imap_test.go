package mail

import (
	"bufio"
	"net"
	"strings"
	"testing"
)

// TestIMAPLiteralSize (security review T3): a server that announces a
// literal of a negative or huge size gets an error, never a panic of the
// process.
func TestIMAPLiteralSize(t *testing.T) {
	for _, size := range []string{"-1", "99999999999"} {
		client, server := net.Pipe()
		c := &imapClient{conn: client, r: bufio.NewReader(client)}
		go func() {
			r := bufio.NewReader(server)
			_, _ = r.ReadString('\n') // the command
			_, _ = server.Write([]byte("* 1 FETCH (BODY[] {" + size + "}\r\n"))
			_ = server.Close()
		}()
		_, err := c.cmd("FETCH 1 BODY[]")
		if err == nil || !strings.Contains(err.Error(), "literal") {
			t.Errorf("literal of size %s: %v", size, err)
		}
		_ = client.Close()
	}
}
