// Command forwarder-shift sets how the sandbox forwarder spreads new connections over the two gateways of a combined
// gateway module, the kind stand-in for the switch of an edge pool: it writes the endpoint files the forwarder's Envoy
// watches, each replaced by a rename, so Envoy never reads half a file. Only new connections follow the weights; a
// connection that is open stays on the gateway that accepted it. With -container the rename runs inside the forwarder
// container: Docker Desktop does not pass a rename on the host to a file watch inside a container.
// Usage: forwarder-shift -dir <endpoint folder> [-container <name> -container-dir <folder>] -primary <LB_IP>
// -secondary <LB_IP_ALT> <primary>/<secondary>
// The weights are whole numbers, at least one of them above zero; a gateway with weight 0 is left out of the files.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// cluster is one forwarder cluster whose endpoints follow the weights: its name in the forwarder config, the gateway
// port it dials and the file it reads them from.
type cluster struct {
	name string
	port int
	file string
}

// clusters are the weighted clusters of the forwarder chart's combined mode.
var clusters = []cluster{
	{name: "gateway_http", port: 80, file: "http.json"},
	{name: "gateway_https", port: 443, file: "https.json"},
}

// weights is the share of new connections each gateway gets.
type weights struct {
	primary, secondary int
}

func parseWeights(value string) (weights, error) {
	a, b, ok := strings.Cut(value, "/")
	p, errP := strconv.Atoi(a)
	s, errS := strconv.Atoi(b)
	if !ok || errP != nil || errS != nil || p < 0 || s < 0 || p+s == 0 || p > 1000 || s > 1000 {
		return weights{}, fmt.Errorf("weights %q must be <primary>/<secondary>, whole numbers from 0 to 1000, not both 0 (for example 100/0, 50/50, 0/100)", value)
	}
	return weights{p, s}, nil
}

// assignment renders the Envoy endpoint discovery file of one cluster: a ClusterLoadAssignment with one endpoint per
// gateway whose weight is above zero.
func assignment(c cluster, w weights, primary, secondary netip.Addr, version string) ([]byte, error) {
	type socket struct {
		Address   string `json:"address"`
		PortValue int    `json:"port_value"`
	}
	type lbEndpoint struct {
		Endpoint struct {
			Address struct {
				SocketAddress socket `json:"socket_address"`
			} `json:"address"`
		} `json:"endpoint"`
		Weight int `json:"load_balancing_weight"`
	}
	var endpoints []lbEndpoint
	for _, e := range []struct {
		addr   netip.Addr
		weight int
	}{{primary, w.primary}, {secondary, w.secondary}} {
		if e.weight == 0 {
			continue
		}
		var ep lbEndpoint
		ep.Endpoint.Address.SocketAddress = socket{Address: e.addr.String(), PortValue: c.port}
		ep.Weight = e.weight
		endpoints = append(endpoints, ep)
	}
	doc := map[string]any{
		"version_info": version,
		"resources": []any{map[string]any{
			"@type":        "type.googleapis.com/envoy.config.endpoint.v3.ClusterLoadAssignment",
			"cluster_name": c.name,
			"endpoints":    []any{map[string]any{"lb_endpoints": endpoints}},
		}},
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode the endpoints of %s: %w", c.name, err)
	}
	return append(out, '\n'), nil
}

// renameFunc moves the temporary file tmp of the endpoint folder to name, both base names in that folder.
type renameFunc func(tmp, name string) error

// localRename renames within dir on this machine.
func localRename(dir string) renameFunc {
	return func(tmp, name string) error {
		if err := os.Rename(filepath.Join(dir, tmp), filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("replace %s: %w", name, err)
		}
		return nil
	}
}

// containerRename renames within the folder dir of the running container, where its file watch sees it.
func containerRename(ctx context.Context, container, dir string) renameFunc {
	return func(tmp, name string) error {
		//nolint:gosec // G204: the container and folder are the arguments of this program, no shell runs.
		out, err := exec.CommandContext(ctx, "docker", "exec", container, "mv", "-f", dir+"/"+tmp, dir+"/"+name).CombinedOutput()
		if err != nil {
			return fmt.Errorf("replace %s in container %s: %w: %s", name, container, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
}

// replace writes data to dir/name through a temporary file in dir and a rename, which Envoy's directory watch sees as
// one change.
func replace(dir, name string, data []byte, rename renameFunc) error {
	tmp, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return fmt.Errorf("create a temporary file in %s: %w", dir, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", tmp.Name(), err)
	}
	// The forwarder container reads the folder as another user.
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod %s: %w", tmp.Name(), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmp.Name(), err)
	}
	return rename(filepath.Base(tmp.Name()), name)
}

// shift writes the endpoint file of every weighted cluster to dir and reports the split on log.
func shift(dir string, rename renameFunc, primaryIP, secondaryIP, value string, now time.Time, log io.Writer) error {
	primary, errP := netip.ParseAddr(primaryIP)
	secondary, errS := netip.ParseAddr(secondaryIP)
	if errP != nil || errS != nil {
		return errors.Join(errP, errS)
	}
	if primary == secondary {
		return fmt.Errorf("primary and secondary are both %s: the two gateways need their own addresses", primary)
	}
	w, err := parseWeights(value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: the forwarder container reads the folder.
		return fmt.Errorf("create %s: %w", dir, err)
	}
	version := strconv.FormatInt(now.UnixNano(), 10)
	for _, c := range clusters {
		data, err := assignment(c, w, primary, secondary, version)
		if err != nil {
			return err
		}
		if err := replace(dir, c.file, data, rename); err != nil {
			return err
		}
	}
	total := w.primary + w.secondary
	fmt.Fprintf(log, "forwarder: new connections %d%% to %s, %d%% to %s (written %s)\n",
		w.primary*100/total, primary, w.secondary*100/total, secondary, now.UTC().Format(time.RFC3339Nano))
	return nil
}

func main() {
	dir := flag.String("dir", "", "the endpoint folder the forwarder watches")
	container := flag.String("container", "", "the running forwarder container that renames the files (none: rename here)")
	containerDir := flag.String("container-dir", "", "the endpoint folder inside the container")
	primary := flag.String("primary", "", "the address of the primary gateway (LB_IP)")
	secondary := flag.String("secondary", "", "the address of the secondary gateway (LB_IP_ALT)")
	flag.Parse()
	if *dir == "" || flag.NArg() != 1 || (*container == "") != (*containerDir == "") {
		fmt.Fprintln(os.Stderr, "usage: forwarder-shift -dir <dir> [-container <name> -container-dir <dir>] -primary <ip> -secondary <ip> <primary>/<secondary>")
		os.Exit(2)
	}
	rename := localRename(*dir)
	if *container != "" {
		rename = containerRename(context.Background(), *container, *containerDir)
	}
	if err := shift(*dir, rename, *primary, *secondary, flag.Arg(0), time.Now(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "forwarder-shift:", err)
		os.Exit(1)
	}
}
