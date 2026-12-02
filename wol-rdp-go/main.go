// wol-rdp-login (Go edition). Headless RDP login client, CLI-compatible with the
// Rust/ironrdp edition in ../wol-rdp: same flags, stdout prefixes and exit codes,
// because /www/cgi-bin/rapi and the session-log tail depend on them.
//
// Why a Go edition: grdp is pure Go (net + icodeface/tls + x/crypto NTLMv2), so it
// cross-compiles for every GOARCH - including mips/mipsle, which Rust+ring cannot
// target. No Cgo anywhere in the chain; always build with CGO_ENABLED=0.
//
// Flow mirrors the Rust edition:
//  1. optional --wait TCP port polling (the LAN host is still waking up after WoL)
//  2. X.224 negotiation requesting PROTOCOL_HYBRID (NLA/CredSSP-NTLMv2 over TLS)
//     or, with --no-nla, PROTOCOL_SSL with credentials carried in ClientInfo
//  3. wait for sec "success" (license finalized); the pdu "ready" event (fired
//     after demand/confirm-active) counts as authenticated too
//  4. hold the connection while the library keeps reading display PDUs - a client
//     that stops reading fills the TCP window and stalls Winlogon session setup
//  5. close: the server leaves the user session Disconnected, shell running
//
// exit codes: 0 session ensured, 1 port-wait timeout, 2 connect/auth failure.
package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/tomatome/grdp/core"
	"github.com/tomatome/grdp/glog"
	"github.com/tomatome/grdp/protocol/nla"
	"github.com/tomatome/grdp/protocol/pdu"
	"github.com/tomatome/grdp/protocol/sec"
	"github.com/tomatome/grdp/protocol/t125"
	"github.com/tomatome/grdp/protocol/tpkt"
	"github.com/tomatome/grdp/protocol/x224"
)

func die(code int, msg string) {
	fmt.Fprintf(os.Stderr, "[wol-rdp-login] %s\n", msg)
	os.Exit(code)
}

func usage() {
	fmt.Println("headless RDP login to create/revive a user session")
	fmt.Println("usage: wol-rdp-login --host IP [--port 3389] --user USER (--pass P | --pass-file PATH)")
	fmt.Println("                     [--domain D] [--wait SECS] [--hold SECS, default 10] [--no-nla]")
	fmt.Println("exit: 0 session ensured, 1 port wait timeout, 2 connect/auth failure")
}

// next consumes the option value at *i (the loop has already stepped past the
// flag itself), mirroring the Rust edition's val().
func next(argv []string, i *int) string {
	if *i >= len(argv) {
		die(2, "missing value for option")
	}
	v := argv[*i]
	*i++
	return v
}

// sessionLogin wires the grdp protocol stack exactly like tomatome/grdp
// client/rdp.go, but with explicit X.224 protocol selection so --no-nla is
// honoured, and with the success/ready event plumbing we need.
func sessionLogin(target, domain, user, pass string, hold time.Duration, useNLA bool) error {
	started := time.Now()

	conn, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		return fmt.Errorf("tcp connect failed: %v", err)
	}

	tp := tpkt.New(core.NewSocketLayer(conn), nla.NewNTLMv2(domain, user, pass))
	x := x224.New(tp)
	if useNLA {
		x.SetRequestedProtocol(x224.PROTOCOL_HYBRID)
	} else {
		x.SetRequestedProtocol(x224.PROTOCOL_SSL)
	}
	mcs := t125.NewMCSClient(x)
	se := sec.NewClient(mcs)
	se.SetUser(user)
	se.SetPwd(pass)
	se.SetDomain(domain)
	p := pdu.NewClient(se)

	tp.SetFastPathListener(se)
	se.SetFastPathListener(p)
	se.SetChannelSender(mcs)
	mcs.SetClientDesktop(1280, 720)

	var once sync.Once
	done := make(chan struct{})
	fail := make(chan error, 4)
	signalDone := func() { once.Do(func() { close(done) }) }
	signalFail := func(e error) {
		select {
		case fail <- e:
		default:
		}
	}

	// Subscribe failure events on every layer: x224 NLA/TLS failures surface as
	// x224 "error" (patched grdp), pre-MCS transport errors relay through x224,
	// and license/finalization failures reach sec/pdu. Without the x224/se
	// listeners a rejection during NLA would hang until the confirm timeout.
	se.On("success", func() { signalDone() })
	se.On("error", func(e error) { signalFail(e) })
	se.On("close", func() { signalFail(errors.New("connection closed during login")) })
	x.On("error", func(e error) { signalFail(e) })
	p.On("ready", func() { signalDone() })
	p.On("error", func(e error) { signalFail(e) })
	p.On("close", func() { signalFail(errors.New("connection closed during login")) })

	// x224.Connect blocks through the NLA (CredSSP) exchange; on return the
	// handshake is done and MCS/PDU finalization continues asynchronously.
	if err := x.Connect(); err != nil {
		return fmt.Errorf("x224 connect failed: %v", err)
	}

	// The budget must cover the hold window: Windows can take ~40 s to finish
	// session arbitration on a cold logon (same lesson as the Rust edition).
	deadline := hold + 150*time.Second
	timer := time.NewTimer(deadline)
	defer timer.Stop()

	select {
	case <-done:
	case e := <-fail:
		return e
	case <-timer.C:
		return fmt.Errorf("login confirmation timeout after %ds", int(deadline/time.Second))
	}

	fmt.Printf("[wol-rdp-login] holding session %ds (read-loop drains PDUs)\n", int(hold/time.Second))
	time.Sleep(hold)

	fmt.Printf("[wol-rdp-login] SESSION READY on %s (nla=%v, %dms)\n",
		target, useNLA, time.Since(started).Milliseconds())
	fmt.Println("[wol-rdp-login] result=0")
	tp.Close()
	return nil
}

func main() {
	// grdp logs to stdout by default; keep our log tail as clean as the Rust edition.
	glog.SetLevel(glog.NONE)

	host := ""
	port := 3389
	user := ""
	pass := ""
	hasPass := false
	passFile := ""
	domain := ""
	wait := 0
	hold := 10
	nlaOn := true

	argv := os.Args
	for i := 1; i < len(argv); {
		arg := argv[i]
		i++
		switch arg {
		case "--host":
			host = next(argv, &i)
		case "--port":
			if v, err := strconv.Atoi(next(argv, &i)); err == nil {
				port = v
			} else {
				port = 3389
			}
		case "--user":
			user = next(argv, &i)
		case "--pass":
			pass = next(argv, &i)
			hasPass = true
		case "--pass-file":
			passFile = next(argv, &i)
		case "--domain":
			domain = next(argv, &i)
		case "--wait":
			if v, err := strconv.Atoi(next(argv, &i)); err == nil {
				wait = v
			}
		case "--hold":
			if v, err := strconv.Atoi(next(argv, &i)); err == nil {
				hold = v
			}
		case "--nla":
			nlaOn = true
		case "--no-nla":
			nlaOn = false
		case "--help", "-h":
			usage()
			os.Exit(0)
		default:
			die(2, "unknown option "+arg)
		}
	}

	if host == "" || user == "" {
		usage()
		die(2, "--host and --user are required")
	}

	if passFile != "" {
		raw, err := os.ReadFile(passFile)
		if err != nil {
			die(2, fmt.Sprintf("cannot read pass file: %v", err))
		}
		os.Remove(passFile)
		pass = string(raw)
		for len(pass) > 0 && (pass[len(pass)-1] == '\n' || pass[len(pass)-1] == '\r') {
			pass = pass[:len(pass)-1]
		}
		hasPass = true
	}
	if !hasPass || pass == "" {
		die(2, "no password (--pass or --pass-file)")
	}

	target := net.JoinHostPort(host, strconv.Itoa(port))
	if wait > 0 {
		fmt.Printf("[wol-rdp-login] waiting up to %ds for %s\n", wait, target)
		deadline := time.Now().Add(time.Duration(wait) * time.Second)
		for {
			c, err := net.DialTimeout("tcp", target, 2*time.Second)
			if err == nil {
				c.Close()
				break
			}
			if time.Now().After(deadline) {
				die(1, "TIMEOUT waiting for RDP port")
			}
			time.Sleep(2 * time.Second)
		}
	}

	started := time.Now()
	if err := sessionLogin(target, domain, user, pass, time.Duration(hold)*time.Second, nlaOn); err != nil {
		die(2, fmt.Sprintf("FAILED after %dms: %v", time.Since(started).Milliseconds(), err))
	}
}
