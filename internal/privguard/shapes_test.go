package privguard

import (
	"strings"
	"testing"
)

// The D-637 false-positive shapes, each modelled on the line that produced it,
// and the near misses that must stay hits. Every private-looking input is
// assembled at run time (C-09).

func chatNum(digits string) string { return j("-1", "00") + digits }

func zeroBoundLines() []string {
	return []string{
		`"minimum": ` + chatNum("0000000000") + `.0,`,
		"low = " + chatNum("000000000"),
	}
}

func barePrefixLines() []string {
	users, volumes := j("/Us", "ers/"), j("/Vol", "umes/")
	home, tmp := j("/ho", "me/"), j("/priv", "ate/tmp")
	win := j(`C:\Us`, `ers\`)
	return []string{
		`{"` + users + ` path", regexp.MustCompile(` + "`" + users + "`" + `)},`,
		`mustFind(t, files, "a.sh:1: ` + volumes + ` path")`,
		"// Keep this as metadata instead of reading " + users + "... at runtime.",
		"// versus " + tmp + "); containment checks above use its canonical form.",
		"under " + tmp + "/ and " + home + "... or " + volumes + "…",
		`strings.HasPrefix(p, "` + home + `") || p == "` + win + `"`,
		`root := "` + users + `"+name`,
	}
}

func concatURLLines() []string {
	pw := j("hunt", "er2")
	return []string{
		`out := failedLine(t, "GET https://bob:` + pw + `"+"@"+"api.example.com/x failed")`,
		`_, _, err = MigrateMissing(ctx, "postgres://u:"+sentinel+"@[bad", nil)`,
		`dsn := "postgres://u:"+cfg.Pass+"@` + j("db.corp.", "io") + `/x"`,
		"u = 'redis://u:'+pw+'@'+host",
	}
}

func cidrLines() []string {
	return []string{
		"/** Canonical IPv4 in Tailscale's " + j("100.64.", "0.0") + "/10 address range. */",
		"allow " + j("10.0.", "0.0") + "/8.",
		`"` + j("192.168.", "1.0") + `/24", "` + j("172.16.", "0.0") + `/12"`,
	}
}

func TestPrivguardZeroBoundIsNotChatId(t *testing.T) {
	assertClean(t, zeroBoundLines()...)
	assertHit(t, "chat-id",
		"chat "+chatNum("1234567890"),
		"chat "+chatNum("0000000001"),
		"chat "+chatNum("1000000000")+".0",
		chatNum("000000000")+" and "+chatNum("9876543210"),
	)
}

func TestPrivguardBarePathPrefixIsNotAHit(t *testing.T) {
	assertClean(t, barePrefixLines()...)
	users, volumes := j("/Us", "ers/"), j("/Vol", "umes/")
	home, tmp := j("/ho", "me/"), j("/priv", "ate/tmp")
	assertHit(t, "abs-path",
		homePath(),
		users+"a",
		users+"_svc",
		users+".hidden/x",
		home+"7",
		home+"张伟/x",
		volumes+"磁盘",
		volumes+"_backup",
		tmp+"/x-1",
		tmp+"dir",
		users+"/alice",    // a doubled separator
		users+".../alice", // the elided part is not the whole path
		volumes+"./disk",
		j(`C:\Us`, `ers\bob`),
		`cd `+volumes+`"My Disk"/src`, // the name is shell-quoted
		"ls "+home+"'bob'",
		`p := "`+users+`" + "alice/work"`, // the name is in the next literal
		"p = '"+home+"'+'.bob'",
	)
}

func TestPrivguardConcatenatedUrlCredentials(t *testing.T) {
	assertClean(t, concatURLLines()...)
	pw, real := j("s3cr3t", "value"), j("host.corp.", "io")
	scheme := j("https", "://bot:")
	assertHit(t, "url-credentials",
		`x("`+scheme+pw+`"+"@"+"`+real+`/x")`,
		`x("`+scheme+`s3c"+"r3t@`+real+`")`, // password split in two literals
		`x("`+scheme+`"+"`+pw+`"+"@`+real+`")`,
		`x("`+scheme+`s3c"+mid+"r3t@`+real+`")`, // literal parts around a variable
		`x("`+scheme+pw+`"+"@"+host)`,           // the host is unknown
		// the host is split, so no part of it may pass for the whole
		`x("`+scheme+pw+`"+"@"+"db"+".corp.`+`io")`,
		`x("`+scheme+pw+`"+"@"+"api.example.com"+".evil.`+`io")`,
		`x("`+scheme+pw+`"+"@"+"db"+domain)`,
		// not an expression: punctuation in a literal password
		`x("`+scheme+`"+a1!+"@`+real+`")`,
	)
}

func TestPrivguardCidrNetworkIsNotAHit(t *testing.T) {
	assertClean(t, cidrLines()...)
	assertHit(t, "ipv4",
		"addr "+ip()+"/24",                      // a host address
		"addr "+j("192.168.", "1.5")+"/8",       // host bits set
		"addr "+j("192.168.", "1.0")+"/25",      // narrower than /24
		"addr "+j("10.20.", "30.40")+"/32",      // one host
		"addr "+j("10.0.", "0.0")+"/32",         // one host, all-zero tail
		"net "+j("10.0.", "0.0"),                // no prefix length
		"url http://"+j("10.0.", "0.0")+":80/8", // a port: a URL, not a range
		"path "+j("10.0.", "0.0")+"/8abc",
		"path "+j("10.0.", "0.0")+"/8/x",
		"path "+j("10.0.", "0.0")+"/240",
		"path "+j("10.0.", "0.0")+"/8.5",
	)
}

func TestPushGatePassesBoundsPrefixesAndRanges(t *testing.T) {
	join := func(ls []string) string { return strings.Join(ls, "\n") + "\n" }
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("fixtures", noreplyAddr, map[string]string{
		"schema.json": join(zeroBoundLines()),
		"paths.go":    join(barePrefixLines()),
		"url_test.go": join(concatURLLines()),
		"net.ts":      join(cidrLines()),
	})
	if err := r.check(""); err != nil {
		t.Fatalf("D-637 shapes must pass the per-PR gate: %v", err)
	}
	r.commit("still bad", noreplyAddr, map[string]string{
		"chat.txt": "chat " + chatNum("1234567890") + "\n",
		"path.txt": homePath() + "\n",
		"url.txt":  j("https", "://bot:", "s3cr3t", `"+"value@`, "host.corp.", "io") + "\n",
		"ip.txt":   "addr " + ip() + "/24\n",
	})
	got := describe(refusal(t, r.check("")))
	for _, want := range []string{"chat.txt@", "path.txt@", "url.txt@", "ip.txt@"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}
