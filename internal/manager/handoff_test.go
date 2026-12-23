package manager

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"conduitvpn/internal/node"
)

func TestConnectPlan(t *testing.T) {
	cases := []struct {
		live          bool
		current, next string
		want          string
	}{
		{true, "vpn-a", "vpn-a", "reuse"},
		{true, "vpn-a", "vpn-b", "handoff"},
		{false, "vpn-a", "vpn-b", "cold"},
		{false, "", "vpn-b", "cold"},
		{true, "", "vpn-b", "handoff"},
	}
	for _, tc := range cases {
		if got := connectPlan(tc.live, tc.current, tc.next); got != tc.want {
			t.Fatalf("connectPlan(%v, %q, %q) = %q, want %q", tc.live, tc.current, tc.next, got, tc.want)
		}
	}
}

func TestSnapshotIncludesTargetNode(t *testing.T) {
	m := testManager(t, "auto", "", "")
	cur := &node.Node{HostName: "vpn-a", IP: "203.0.113.10", ConfigText: "SECRET-A"}
	tgt := &node.Node{HostName: "vpn-b", IP: "203.0.113.20", ConfigText: "SECRET-B"}
	m.defaultSlot.mu.Lock()
	m.defaultSlot.current = cur
	m.defaultSlot.target = tgt
	m.defaultSlot.state = StateConnecting
	m.defaultSlot.stateDetail = tgt.HostName
	m.defaultSlot.mu.Unlock()

	snap := m.Snapshot()
	if snap.State != string(StateConnecting) {
		t.Fatalf("state = %s", snap.State)
	}
	if snap.CurrentNode == nil || snap.CurrentNode.HostName != "vpn-a" {
		t.Fatalf("current = %+v", snap.CurrentNode)
	}
	if snap.TargetNode == nil || snap.TargetNode.HostName != "vpn-b" {
		t.Fatalf("target = %+v", snap.TargetNode)
	}
}

func TestCurrentNodeMutationsDoNotRaceWithCandidateReaders(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	tcpAddr := ln.Addr().(*net.TCPAddr)

	m := testManager(t, "auto", "", "")
	initial := []*node.Node{
		{
			HostName:    "vpn-a",
			IP:          "1.1.1.1",
			Score:       9000,
			ConfigText:  "client\ndev tun\nremote 1.1.1.1 443 tcp\n",
			RemoteHost:  "127.0.0.1",
			RemotePort:  tcpAddr.Port,
			RemoteProto: "tcp",
			Tested:      true,
			LatencyMS:   40,
			LastAliveAt: time.Now().UTC().Format(time.RFC3339),
		},
	}
	m.setCandidatePool(initial)

	snapNodes := m.candidateSnapshot()
	m.setCurrent(snapNodes[0])

	// Verify setCurrent isolates m.current from the candidate pool pointer.
	if m.currentNode() == snapNodes[0] {
		t.Fatal("m.current must not share a mutable *node.Node pointer with candidatePool")
	}

	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			m.markNodeAlive(snapNodes[0])
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			m.measureLiveLatency(ctx, snapNodes[0])
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			existing := m.existingNodesForMerge()
			_ = m.collectRetainedHistory(existing, map[string]struct{}{}, time.Now().UTC(), time.Hour)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			cur := m.currentNode()
			if cur != nil {
				_ = cur.LastAliveAt
				_ = cur.LatencyMS
			}
			_ = m.Snapshot()
		}
	}()
	wg.Wait()
}

func TestAdoptTunnelIsolatesCurrentNode(t *testing.T) {
	m := testManager(t, "auto", "", "")
	src := &node.Node{HostName: "vpn-next", IP: "1.1.1.1", LatencyMS: 35}
	m.setTarget(src)
	m.adoptTunnel(nil, src)

	src.LatencyMS = 999
	cur := m.currentNode()
	if cur == nil {
		t.Fatal("current node is nil after adoptTunnel")
	}
	if cur == src || cur.LatencyMS != 35 {
		t.Fatalf("adoptTunnel did not isolate current node: cur=%+v", cur)
	}
	if snap := m.Snapshot(); snap.TargetNode != nil {
		t.Fatalf("target node not cleared after adoptTunnel: %+v", snap.TargetNode)
	}
}
