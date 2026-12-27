package cli

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// clusterCmd manages the network of the cluster (instance administrators;
// plan-cluster-relay-technik.md): the nodes, a token for a new node, the
// joining of this node and revoking one.
func (e *env) clusterCmd(args []string) error {
	usage := errors.New(`usage: ewiki cluster nodes
       ewiki cluster token           a token to join, valid for 10 minutes, shown once
       ewiki cluster join TOKEN      on the new node: makes its key in cluster.dir and joins
       ewiki cluster revoke NODE-ID  the node is no longer accepted (within seconds)
       ewiki cluster security KEX[,KEX...] SIGNATURE
                                     the methods: key exchanges in order (X25519MLKEM768,
                                     SecP256r1MLKEM768, SecP384r1MLKEM1024, MLKEM1024) and
                                     ML-DSA-44, ML-DSA-65 or ML-DSA-87
       ewiki cluster authority       a new authority with the signature method of the settings`)
	if len(args) == 0 {
		return usage
	}
	switch {
	case args[0] == "nodes" && len(args) == 1:
		return e.api([]string{"GET", "/api/v1/instance/cluster"})
	case args[0] == "token" && len(args) == 1:
		return e.api([]string{"POST", "/api/v1/instance/cluster/tokens"})
	case args[0] == "join" && len(args) == 2:
		b, err := json.Marshal(map[string]string{"token": args[1]})
		if err != nil {
			return err
		}
		return e.api([]string{"POST", "/api/v1/instance/cluster/join", string(b)})
	case args[0] == "security" && len(args) == 3:
		b, err := json.Marshal(map[string]any{"key_exchange": strings.Split(args[1], ","), "signature": args[2]})
		if err != nil {
			return err
		}
		return e.api([]string{"PUT", "/api/v1/instance/cluster/security", string(b)})
	case args[0] == "authority" && len(args) == 1:
		return e.api([]string{"POST", "/api/v1/instance/cluster/authority"})
	case args[0] == "revoke" && len(args) == 2:
		if n, err := strconv.ParseInt(args[1], 10, 64); err != nil || n <= 0 {
			return usage
		}
		return e.api([]string{"DELETE", "/api/v1/instance/cluster/nodes/" + args[1]})
	}
	return usage
}
