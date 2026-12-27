package tools

import (
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Outbound reports whether a script plainly publishes, uploads or acts on another machine. It
// reads commands and their arguments, so a branch called release, a commit message about a
// push or a download with headers does not count. It cannot see what a program does while it
// runs; docs/CHAT-ACCESS.md says what that leaves to the owner.
func Outbound(script string, env ...map[string]string) bool {
	return len(OutboundScopes(script, env...)) > 0
}

// OutboundScopes names each outward act of a script, in the words an approval for it would
// cover, such as "git push origin" or "ssh build.example". It is empty when nothing is sent. env
// is what the shell already exports, so an address in a variable is known.
func OutboundScopes(script string, env ...map[string]string) []string {
	return outwardOf(scanShell(script, env...))
}

func outwardOf(cmds []shellCommand) []string {
	var out []string
	for _, c := range cmds {
		if s := outward(c); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// UsesNetwork reports whether a script runs a command that talks to another machine by nature.
// It matters only when the arguments also hold a secret: a token for a service on this device
// goes nowhere.
func UsesNetwork(script string, env ...map[string]string) bool {
	for _, c := range scanShell(script, env...) {
		args := c.args[1:]
		switch base(c.args[0]) {
		case "curl":
			if !allLoopback(curlHosts(args)) {
				return true
			}
		case "wget", "http", "https", "xh":
			var hosts []string
			for _, a := range args {
				if strings.Contains(a, "://") {
					hosts = append(hosts, urlHost(a))
				}
			}
			if !allLoopback(hosts) {
				return true
			}
		case "ssh", "scp", "sftp", "rsync", "nc", "ncat", "socat", "telnet":
			if outward(c) != "" {
				return true
			}
		case "ftp", "gh", "glab":
			return true
		case "git":
			_, rest := operands(args, "-C", "-c", "--git-dir", "--work-tree", "--namespace")
			switch first(rest) {
			case "push", "fetch", "pull", "clone", "ls-remote", "remote", "submodule", "lfs", "send-email", "archive":
				return true
			}
		}
	}
	return false
}

func allLoopback(hosts []string) bool {
	for _, h := range hosts {
		if !loopback(h) {
			return false
		}
	}
	return len(hosts) > 0
}

// operands splits args into flags and the rest. withValue lists flags whose next word is a value.
func operands(args []string, withValue ...string) (flags, rest []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return flags, append(rest, args[i+1:]...)
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			if slices.Contains(withValue, a) && i+1 < len(args) {
				i++
			}
			continue
		}
		rest = append(rest, a)
	}
	return flags, rest
}

func hasFlag(flags []string, names ...string) bool {
	for _, f := range flags {
		name, _, _ := strings.Cut(f, "=")
		if slices.Contains(names, name) {
			return true
		}
	}
	return false
}

func first(a []string) string {
	if len(a) > 0 {
		return a[0]
	}
	return ""
}

func loopback(host string) bool {
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// urlHost is the host of an address as a command line has it, "" when that is only known at run
// time. A port that is still a variable does not hide the host in front of it.
func urlHost(s string) string {
	if _, rest, ok := strings.Cut(s, "://"); ok {
		s = rest
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndexByte(s, '@'); i >= 0 {
		s = s[i+1:]
	}
	if strings.HasPrefix(s, "[") {
		s, _, _ = strings.Cut(s[1:], "]")
	} else {
		s, _, _ = strings.Cut(s, ":")
	}
	if strings.ContainsAny(s, "$`{") {
		return ""
	}
	return strings.ToLower(s)
}

func localPath(s string) bool {
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || strings.HasPrefix(s, "file://") || s == "." || s == ".."
}

// remoteSpec returns the host of an scp or rsync operand such as user@host:path.
func remoteSpec(s string) string {
	if strings.HasPrefix(s, "rsync://") || strings.HasPrefix(s, "scp://") || strings.HasPrefix(s, "sftp://") {
		return urlHost(s)
	}
	i := strings.IndexByte(s, ':')
	if i <= 0 || strings.ContainsRune(s[:i], '/') {
		return ""
	}
	h := s[:i]
	if at := strings.LastIndexByte(h, '@'); at >= 0 {
		h = h[at+1:]
	}
	return strings.ToLower(h)
}

// publishVerbs are tools whose named subcommand publishes. The value lists the subcommands.
var publishVerbs = map[string][]string{
	"npm": {"publish", "unpublish", "deprecate"}, "pnpm": {"publish", "unpublish"}, "yarn": {"publish", "npm publish"}, "bun": {"publish"},
	"cargo": {"publish", "yank"}, "twine": {"upload"}, "gem": {"push", "yank"}, "uv": {"publish"}, "poetry": {"publish"}, "hatch": {"publish"},
	"flit": {"publish"}, "nuget": {"push"}, "dotnet": {"nuget push"}, "mvn": {"deploy"}, "gradle": {"publish"}, "gradlew": {"publish"},
	"goreleaser": {"release"}, "mkdocs": {"gh-deploy"}, "gh-pages": {""}, "localtunnel": {""}, "lt": {""}, "netlify-cli": {"deploy"}, "firebase-tools": {"deploy"}, "lerna": {"publish"}, "changeset": {"publish"}, "semantic-release": {""}, "ngrok": {"http", "tcp", "tls", "start"}, "helm": {"push", "install", "upgrade", "uninstall"}, "vsce": {"publish"}, "ovsx": {"publish"},
	"terraform": {"apply", "destroy", "import"}, "tofu": {"apply", "destroy", "import"}, "pulumi": {"up", "destroy"},
	"vercel": {"deploy", "remove", "rollback", "promote"}, "netlify": {"deploy"}, "wrangler": {"deploy", "publish", "delete"}, "firebase": {"deploy"},
	"fly": {"deploy", "launch", "destroy"}, "flyctl": {"deploy", "launch", "destroy"}, "heroku": {"create", "destroy"}, "railway": {"up"}, "surge": {""},
	"snapcraft": {"upload", "push"}, "fastlane": {"deliver", "supply", "release"},
}

var sendsMail = map[string]bool{"mail": true, "mailx": true, "sendmail": true, "mutt": true, "msmtp": true, "swaks": true}

// inlineSend finds an upload in inline Python, Node or similar program text.
// A session or client is as often a database's, so there the call must name an address.
var inlineSend = regexp.MustCompile(`(?i)\b(requests|httpx|axios)\.(post|put|patch|delete)\s*\(|\b(session|client)\.(post|put|patch|delete)\s*\(\s*(f?["'` + "`" + `]|\w*ur[li])|\b(urlopen|Request)\s*\([^)]*,\s*(data\s*=|b["'])|\bsmtplib\b|\bparamiko\b|\bmethod\s*[:=]\s*["'](POST|PUT|PATCH|DELETE)["']`)

// inlineCall is a send with its address written out.
var inlineCall = regexp.MustCompile(`(?i)\b(?:requests|httpx|axios|session|client)\.(?:post|put|patch|delete)\s*\(\s*f?["'` + "`" + `](https?://[^"'` + "`" + `]*)`)

// publishes reports a command line of a tool that can publish, as npx and the like run it.
func publishes(a []string) bool {
	_, ok := publishVerbs[base(a[0])]
	return ok
}

// localClient is a call with a path in place of an address, as test clients of web frameworks
// take it.
var localClient = regexp.MustCompile(`(?i)\.(post|put|patch|delete)\s*\(\s*f?["'` + "`" + `]/`)

// runsCode reports whether a command runs program text it is given, unlike cat or tee, which only
// write it down.
func runsCode(name string) bool {
	return interpreters[name] || strings.HasPrefix(name, "python") || slices.Contains([]string{"nodejs", "deno", "bun", "tsx", "ts-node", "uv", "poetry", "pipenv", "ipython", "osascript"}, name)
}

var inlineURL = regexp.MustCompile(`(?i)https?://([a-z0-9.\-\[\]:]+)`)

func outward(c shellCommand) string {
	name, args := base(c.args[0]), c.args[1:]
	for _, f := range slices.Concat(c.to, c.from) {
		// bash opens a connection for these names.
		if p := strings.Split(f, "/"); len(p) > 3 && p[1] == "dev" && (p[2] == "tcp" || p[2] == "udp") && !loopback(p[3]) {
			return "connection to " + p[3]
		}
	}
	switch name {
	case "git":
		return gitOutward(args)
	case "curl":
		return curlOutward(args, c.reads)
	case "wget":
		return wgetOutward(args, c.reads)
	case "http", "https", "xh":
		_, rest := operands(args)
		sends, host := false, ""
		for i, a := range rest {
			switch {
			case i == 0 && slices.Contains([]string{"POST", "PUT", "PATCH", "DELETE"}, strings.ToUpper(a)):
				sends = true
			case i == 0 && slices.Contains([]string{"GET", "HEAD", "OPTIONS"}, strings.ToUpper(a)):
			case host == "":
				host = urlHost(strings.TrimPrefix(a, ":"))
				if strings.HasPrefix(a, ":") {
					host = "localhost"
				}
			case strings.Contains(a, "==") || strings.Contains(a, ":") && !strings.Contains(a, "="):
			case strings.ContainsAny(a, "=@"):
				sends = true
			}
		}
		if sends && !loopback(host) {
			return "upload to " + host
		}
	case "ssh", "mosh", "telnet", "ftp", "lftp", "ssh-copy-id":
		flags, rest := operands(args, "-b", "-c", "-D", "-E", "-e", "-F", "-I", "-i", "-J", "-L", "-l", "-m", "-O", "-o", "-p", "-Q", "-R", "-S", "-W", "-w")
		if hasFlag(flags, "-V", "-G", "-Q") || len(rest) == 0 {
			return ""
		}
		host := rest[0]
		if at := strings.LastIndexByte(host, '@'); at >= 0 {
			host = host[at+1:]
		}
		if strings.Contains(host, "://") {
			host = urlHost(host)
		}
		if loopback(host) {
			return ""
		}
		return name + " " + strings.ToLower(host)
	case "scp", "sftp", "rsync":
		_, rest := operands(args, "-e", "-i", "-P", "-F", "-o", "-l", "-c", "-J", "-S", "--rsh", "--exclude", "--include", "--files-from", "--exclude-from")
		for _, a := range rest {
			if h := remoteSpec(a); h != "" && !loopback(h) {
				return name + " " + h
			}
		}
		if name == "sftp" && len(rest) > 0 {
			return "sftp " + rest[0]
		}
	case "nc", "ncat", "netcat":
		flags, rest := operands(args, "-w", "-s", "-p", "-X", "-x", "-i", "-e")
		for _, f := range flags {
			if !strings.HasPrefix(f, "--") && strings.ContainsAny(f, "lzU") || f == "--listen" || f == "--unixsock" {
				return "" // waits, only looks, or stays on this device
			}
		}
		if h := first(rest); h != "" && !loopback(h) {
			return name + " " + h
		}
	case "socat":
		for _, a := range args {
			up := strings.ToUpper(a)
			for _, p := range []string{"TCP:", "TCP4:", "TCP6:", "TCP-CONNECT:", "OPENSSL:", "UDP:", "SSL:"} {
				if strings.HasPrefix(up, p) {
					if h, _, _ := strings.Cut(a[len(p):], ":"); !loopback(h) {
						return "socat " + strings.ToLower(h)
					}
				}
			}
		}
	case "gh", "glab":
		return ghOutward(name, args)
	case "docker", "podman", "buildah", "skopeo", "nerdctl", "oras", "crane":
		flags, rest := operands(args, "-H", "--host", "--context", "-c", "-f", "--file", "-t", "--tag", "--platform", "--build-arg", "-p", "--project-name", "--name", "-v", "-e", "--network", "--authfile")
		verb := first(rest)
		if verb == "push" && len(rest) > 1 && loopback(urlHost(rest[len(rest)-1])) {
			return "" // a registry on this device
		}
		if n := len(rest); verb == "push" && n > 2 && slices.ContainsFunc([]string{"oci:", "oci-archive:", "docker-archive:", "docker-daemon:", "dir:", "containers-storage:"}, func(p string) bool { return strings.HasPrefix(rest[n-1], p) }) {
			return "" // a file here
		}
		switch {
		case verb == "push" || verb == "compose" && slices.Contains(rest[1:], "push") || verb == "manifest" && slices.Contains(rest[1:], "push") || (verb == "image" || verb == "buildx") && len(rest) > 1 && rest[1] == "push":
			return name + " push" + last(rest, "push")
		case (verb == "build" || verb == "buildx" || verb == "bake") && hasFlag(flags, "--push"):
			return name + " build --push"
		case (verb == "copy" || verb == "cp" || verb == "sync") && (name == "skopeo" || name == "oras" || name == "crane"):
			if dst := rest[len(rest)-1]; name != "skopeo" || strings.HasPrefix(dst, "docker://") {
				return name + " " + verb + " " + dst
			}
		}
	case "kubectl", "oc":
		_, rest := operands(args, "-n", "--namespace", "--context", "--kubeconfig", "-l", "-o", "-f")
		switch first(rest) {
		case "", "get", "describe", "logs", "version", "config", "explain", "top", "api-resources", "api-versions", "cluster-info", "diff", "kustomize", "completion", "help", "auth":
			return ""
		}
		if slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--dry-run") && a != "--dry-run=none" }) {
			return ""
		}
		for i, a := range args {
			v, ok := strings.CutPrefix(a, "--context=")
			if a == "--context" && i+1 < len(args) {
				v, ok = args[i+1], true
			}
			if ok && (strings.HasPrefix(v, "kind-") || strings.HasPrefix(v, "k3d-") || v == "minikube" || v == "docker-desktop") {
				return "" // a cluster on this device
			}
		}
		return name + " " + rest[0]
	case "cloudflared":
		if _, rest := operands(args, "--config", "--url"); first(rest) == "tunnel" && (len(rest) == 1 && len(args) > 1 || len(rest) > 1 && slices.Contains([]string{"run", "create", "route", "delete"}, rest[1])) {
			return "cloudflared tunnel"
		}
	case "tailscale":
		if len(args) > 1 && args[0] == "funnel" && args[1] != "status" && args[1] != "reset" {
			return "tailscale funnel"
		}
	case "ansible", "ansible-playbook":
		if !hasFlag(args, "--version", "--help", "--syntax-check", "--list-hosts") && !slices.ContainsFunc(args, func(a string) bool {
			return strings.HasPrefix(a, "localhost") || a == "local" || strings.HasSuffix(a, "=local")
		}) {
			return name
		}
	case "aws", "gcloud", "az", "gsutil", "s3cmd", "rclone", "mc", "b2":
		return cloudOutward(name, args)
	case "sol":
		if SolEffect(args) == EffectExternal {
			_, rest := operands(args)
			return strings.TrimSpace("sol " + strings.Join(rest[:min(2, len(rest))], " "))
		}
	}
	if sendsMail[name] && len(args) > 0 && !hasFlag(args, "--version", "--help") {
		return "send mail"
	}
	if verbs, ok := publishVerbs[name]; ok {
		if name == "cargo" && strings.HasPrefix(first(args), "+") {
			args = args[1:] // the toolchain
		}
		if name == "yarn" && first(args) == "workspace" && len(args) > 2 {
			args = args[2:]
		}
		flags, rest := operands(args, "--registry", "--tag", "--otp", "--access", "--token", "-C", "--prefix", "--manifest-path", "-p", "-f", "--config", "-c", "--filter", "-w", "--workspace")
		if hasFlag(flags, "--dry-run", "-n", "--snapshot", "--help", "-h", "--version") && name != "npm" || hasFlag(flags, "--dry-run", "--help", "-h") {
			return ""
		}
		for i, a := range args {
			if v, ok := strings.CutPrefix(a, "--registry="); ok && loopback(urlHost(v)) || a == "--registry" && i+1 < len(args) && loopback(urlHost(args[i+1])) {
				return ""
			}
		}
		for _, v := range verbs {
			switch {
			case v == "":
				return name
			case v == strings.Join(rest[:min(len(strings.Fields(v)), len(rest))], " "):
				return name + " " + v
			case (name == "mvn" || strings.HasPrefix(name, "gradle")) && slices.ContainsFunc(rest, func(t string) bool { return t == v || strings.HasSuffix(t, ":"+v) }):
				return name + " " + v
			}
		}
		if name == "vercel" && (len(rest) == 0 || hasFlag(flags, "--prod")) && !hasFlag(flags, "-v") {
			return "vercel deploy"
		}
		if name == "goreleaser" && len(rest) == 0 && len(flags) > 0 {
			return "goreleaser release"
		}
		if name != "uv" && name != "poetry" && name != "bun" { // these run code too
			return ""
		}
	}
	if c.code != "" && runsCode(name) && inlineSend.MatchString(c.code) {
		urls := inlineURL.FindAllStringSubmatch(c.code, -1)
		if own := inlineCall.FindAllStringSubmatch(c.code, -1); len(own) == len(inlineSend.FindAllString(c.code, -1)) {
			urls = nil // each call says itself where it goes; other addresses are only data
			for _, u := range own {
				urls = append(urls, u[1:])
			}
		}
		for _, u := range urls {
			if h := urlHost(u[0]); h != "" && !loopback(h) {
				return "upload to " + h
			}
		}
		if len(urls) == 0 && !localClient.MatchString(c.code) {
			return name + " upload"
		}
	}
	return ""
}

func last(rest []string, after string) string {
	if i := slices.Index(rest, after); i >= 0 && i+1 < len(rest) {
		return " " + rest[len(rest)-1]
	}
	return ""
}

func gitOutward(args []string) string {
	// Global options come before the subcommand.
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		two := args[0] == "-C" || args[0] == "-c" || args[0] == "--git-dir" || args[0] == "--work-tree" || args[0] == "--namespace"
		args = args[1:]
		if two && len(args) > 0 {
			args = args[1:]
		}
	}
	if len(args) == 0 {
		return ""
	}
	sub, args := args[0], args[1:]
	if sub == "lfs" && len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "subtree":
		if first(args) == "push" {
			return "git subtree push"
		}
	case "send-email", "send-pack":
		return "git " + sub
	case "svn", "p4":
		if v := first(args); v == "dcommit" || v == "submit" {
			return "git " + sub + " " + v
		}
	case "push":
		flags, rest := operands(args, "-o", "--push-option", "--repo", "--receive-pack")
		if hasFlag(flags, "--dry-run", "-n", "--help", "-h") {
			return ""
		}
		remote := first(rest)
		if localPath(remote) || strings.Contains(remote, "://") && loopback(urlHost(remote)) {
			return ""
		}
		if remote == "" {
			remote = "(default remote)"
		}
		if u, err := url.Parse(remote); err == nil && u.User != nil {
			u.User = nil // never show or store a credential
			remote = u.String()
		}
		s := "git push " + remote
		force := hasFlag(flags, "--force", "-f", "--force-with-lease", "--mirror", "--delete", "-d", "--prune")
		for i, ref := range rest {
			force = force || i > 0 && (strings.HasPrefix(ref, "+") || strings.HasPrefix(ref, ":"))
		}
		if force {
			s += ", rewriting or deleting"
		}
		return s
	}
	return ""
}

// curlValue lists curl's short options that take a value.
const curlValue = "AbcCdDeEFhHKmoPQrtTuUwxXyYz"

func curlOutward(args []string, reads bool) string {
	hosts, sends := curlRequest(args)
	if !sends && !reads {
		return ""
	}
	return uploadTo(hosts)
}

func curlHosts(args []string) []string { hosts, _ := curlRequest(args); return hosts }

// curlRequest is where a curl command goes, and whether it sends more than a question. A request
// through a Unix socket stays on this device; one through a proxy goes to the proxy too.
func curlRequest(args []string) (hosts []string, sends bool) {
	data, get, config, upload, socket := false, false, false, false, false
	method := ""
	value := func(opt, v string) {
		switch opt {
		case "d", "--data", "--data-raw", "--data-binary", "--data-ascii", "--data-urlencode", "--json":
			data = true
			upload = upload || strings.HasPrefix(v, "@") || strings.Contains(v, "=@")
		case "F", "--form", "--form-string", "T", "--upload-file":
			data, upload = true, true
		case "X", "--request":
			method = strings.ToUpper(v)
		case "K", "--config":
			config = true
		case "--url", "x", "--proxy", "--preproxy", "--socks5", "--socks5-hostname":
			hosts = append(hosts, urlHost(v))
		case "--connect-to", "--resolve":
			hosts = append(hosts, urlHost(v[strings.LastIndexByte(strings.TrimRight(v, ":0123456789"), ':')+1:]))
		case "--unix-socket", "--abstract-unix-socket":
			socket = true
		}
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, "--"):
			name, v, has := strings.Cut(a, "=")
			if name == "--get" {
				get = true
				continue
			}
			takes := false
			switch name {
			case "--data", "--data-raw", "--data-binary", "--data-ascii", "--data-urlencode", "--json", "--form", "--form-string", "--upload-file", "--request", "--config", "--url",
				"--header", "--output", "--user", "--user-agent", "--cookie", "--cookie-jar", "--referer", "--max-time", "--connect-timeout", "--retry", "--retry-delay", "--retry-max-time",
				"--proxy", "--range", "--write-out", "--cacert", "--cert", "--key", "--resolve", "--interface", "--limit-rate", "--max-redirs", "--output-dir", "--url-query", "--cert-type", "--key-type", "--pass", "--netrc-file", "--keepalive-time", "--request-target", "--etag-save", "--etag-compare", "--trace", "--trace-ascii", "--expect100-timeout", "--speed-limit", "--speed-time", "--local-port", "--dns-servers", "--capath", "--create-file-mode", "--unix-socket", "--abstract-unix-socket", "--preproxy", "--socks5", "--socks5-hostname", "--dump-header", "--ciphers", "--continue-at", "--max-filesize", "--proto", "--tls-max", "--noproxy", "--connect-to", "--stderr", "--time-cond", "--oauth2-bearer":
				takes = true
			}
			if takes && !has && i+1 < len(args) {
				i++
				v = args[i]
			}
			value(name, v)
		case strings.HasPrefix(a, "-") && len(a) > 1:
			for j := 1; j < len(a); j++ {
				if a[j] == 'G' {
					get = true
				}
				if strings.IndexByte(curlValue, a[j]) < 0 {
					continue
				}
				v := a[j+1:]
				if v == "" && i+1 < len(args) {
					i++
					v = args[i]
				}
				value(string(a[j]), v)
				break
			}
		default:
			hosts = append(hosts, urlHost(a))
		}
	}
	safe := method == "" || method == "GET" || method == "HEAD" || method == "OPTIONS"
	if socket {
		return []string{"localhost"}, false
	}
	return hosts, config || !safe || data && !get || upload
}

func uploadTo(hosts []string) string {
	seen := false
	for _, h := range hosts {
		if h == "" || !loopback(h) {
			if h == "" {
				h = "an address chosen at run time"
			}
			return "upload to " + h
		}
		seen = true
	}
	if seen {
		return ""
	}
	return "upload to an address chosen at run time"
}

func wgetOutward(args []string, reads bool) string {
	sends := reads
	var hosts []string
	flags, rest := operands(args, "-O", "-o", "-P", "-U", "-t", "-T", "--header", "--user-agent", "--output-document", "--directory-prefix", "--tries", "--timeout", "--method", "--post-data", "--post-file", "--body-data", "--body-file", "-A", "-R", "-l", "-D")
	for i, a := range args {
		name, v, has := strings.Cut(a, "=")
		if !has && i+1 < len(args) {
			v = args[i+1]
		}
		switch name {
		case "--post-data", "--post-file", "--body-data", "--body-file":
			sends = true
		case "--method":
			v = strings.ToUpper(v)
			sends = sends || v != "GET" && v != "HEAD" && v != "OPTIONS"
		}
	}
	_ = flags
	if !sends {
		return ""
	}
	for _, u := range rest {
		hosts = append(hosts, urlHost(u))
	}
	return uploadTo(hosts)
}

func ghOutward(name string, args []string) string {
	flags, rest := operands(args, "-R", "--repo", "-X", "--method", "-H", "--header", "-f", "-F", "--field", "--raw-field", "--input", "-q", "--jq", "-t", "--template", "--json", "-L", "--limit", "-b", "--body", "--title", "-B", "--base", "-s", "--state")
	group, verb := first(rest), ""
	if len(rest) > 1 {
		verb = rest[1]
	}
	if hasFlag(flags, "--help", "-h", "--version") {
		return ""
	}
	switch group {
	case "", "version", "help", "status", "search", "browse", "completion", "config", "extension", "alias", "ci":
		return ""
	case "auth":
		return ""
	case "api":
		method := ""
		for i, a := range args {
			if a == "-X" || a == "--method" {
				if i+1 < len(args) {
					method = args[i+1]
				}
			} else if v, ok := strings.CutPrefix(a, "--method="); ok {
				method = v
			} else if v, ok := strings.CutPrefix(a, "-X"); ok {
				method = strings.TrimPrefix(v, "=")
			}
		}
		if method = strings.ToUpper(method); method != "" && method != "GET" {
			return name + " api " + method + " " + verb
		}
		if hasFlag(flags, "-f", "-F", "--field", "--raw-field", "--input") && method != "GET" {
			return name + " api " + verb
		}
		return ""
	}
	switch verb {
	case "", "list", "ls", "view", "status", "diff", "checks", "checkout", "clone", "watch", "download", "verify", "set-default", "code", "ssh-config", "get":
		return ""
	}
	return name + " " + group + " " + verb
}

func cloudOutward(name string, args []string) string {
	flags, rest := operands(args, "--profile", "--region", "--output", "--query", "--project", "--format", "--config", "--endpoint-url", "--subscription", "-g", "--resource-group", "--zone")
	if hasFlag(flags, "--help", "--version", "--dryrun", "--dry-run", "-n") {
		return ""
	}
	for i, a := range args {
		if v, ok := strings.CutPrefix(a, "--endpoint-url="); ok && loopback(urlHost(v)) || a == "--endpoint-url" && i+1 < len(args) && loopback(urlHost(args[i+1])) {
			return "" // a stand-in on this device
		}
	}
	joined := strings.Join(rest, " ")
	switch name {
	case "rclone":
		switch first(rest) {
		case "copy", "sync", "move", "copyto", "moveto", "bisync":
			if len(rest) > 2 && !strings.Contains(rest[2], ":") {
				return "" // a download
			}
			return "rclone " + rest[0]
		case "delete", "purge", "deletefile", "rcat", "link", "mkdir", "rmdir", "rmdirs":
			return "rclone " + rest[0]
		}
		return ""
	case "gsutil", "s3cmd", "mc", "b2":
		switch first(rest) {
		case "cp", "mv", "rsync", "sync", "put", "rm", "del", "mb", "rb", "mirror", "share", "setacl", "acl":
			if n := len(rest); n > 1 && localPath(rest[n-1]) && (rest[0] == "cp" || rest[0] == "sync" || rest[0] == "rsync") {
				return ""
			}
			return name + " " + rest[0]
		}
		return ""
	case "aws":
		if first(rest) == "s3" && len(rest) > 1 {
			switch rest[1] {
			case "ls", "presign":
				return ""
			case "cp", "sync", "mv":
				if n := len(rest); n > 3 && !strings.HasPrefix(rest[n-1], "s3://") && rest[1] != "mv" {
					return ""
				}
			}
			return "aws s3 " + rest[1]
		}
		if len(rest) < 2 {
			return ""
		}
		for _, p := range []string{"get", "list", "describe", "ls", "help", "head", "wait", "configure"} {
			if strings.HasPrefix(rest[1], p) || rest[0] == "configure" {
				return ""
			}
		}
		return "aws " + rest[0] + " " + rest[1]
	}
	for _, w := range rest {
		switch w {
		case "create", "delete", "update", "deploy", "submit", "patch", "set", "add", "remove", "start", "stop", "import", "upload", "apply", "ssh", "scp", "cp", "rm", "up":
			if strings.HasPrefix(joined, "config ") || strings.HasPrefix(joined, "auth ") {
				return ""
			}
			i := slices.Index(rest, w)
			return name + " " + strings.Join(rest[:i+1], " ")
		}
	}
	return ""
}

// ---- Sol ----

// solOutwardVerbs reach other people or give something away.
var solOutwardVerbs = []string{"send", "share", "unshare", "invite", "respond", "publish", "post", "reply", "forward", "comment", "message", "call", "notify", "accept", "grant", "announce", "broadcast", "email", "sms"}
var solReadVerbs = []string{"list", "ls", "get", "read", "search", "find", "show", "view", "status", "info", "today", "upcoming", "agenda", "history", "count", "help", "version", "whoami", "devices", "actions", "log", "logs", "tree", "stat", "cat", "head", "check", "lookup", "describe", "exists", "preview", "recent", "summary", "inbox"}

func solVerb(v string) Effect {
	v = strings.ToLower(v)
	parts := strings.FieldsFunc(v, func(r rune) bool { return r == '_' || r == '-' || r == '.' })
	if len(parts) == 0 {
		return EffectChange
	}
	for _, p := range parts {
		if slices.Contains(solOutwardVerbs, p) {
			// unread_messages or list_messages read; the verb leads.
			if p != parts[0] && slices.Contains(solReadVerbs, parts[0]) {
				break
			}
			return EffectExternal
		}
	}
	if slices.Contains(solReadVerbs, parts[0]) {
		return EffectRead
	}
	return EffectChange
}

// solCLI are the sol command's own verbs that solVerb would misread. Sharing a port with nobody
// named is private to the owner's own devices.
var solCLI = map[string]Effect{
	"service add": EffectChange, "service list": EffectRead, "service remove": EffectChange,
	"tunnel open": EffectChange, "tunnel list": EffectRead, "tunnel close": EffectChange,
	"app install": EffectChange, "app connect": EffectChange, "app remove": EffectChange, "app run": EffectChange, "apps": EffectRead,
	"theme list": EffectRead, "theme set": EffectChange, "transports list": EffectRead, "people list": EffectRead, "events": EffectRead,
	// These reach another person or device, or cut this one off from Sol.
	"pair": EffectExternal, "people set": EffectExternal, "ssh": EffectExternal, "nc": EffectExternal, "stop": EffectExternal, "restart": EffectExternal,
	"people": EffectRead, "transports": EffectRead, "transports enable": EffectChange, "transports disable": EffectChange, "theme settings": EffectChange,
	"anchor setup": EffectExternal, "anchor authorize": EffectExternal, "anchor revoke": EffectExternal, "anchor offer": EffectExternal, "anchor unoffer": EffectExternal, "network-install": EffectExternal, "network-setup": EffectExternal,
}

// SolEffect says what a Sol command or action does, from its name: reads, changes the owner's
// own things, or reaches other people. args are the words after `sol`; an app action is
// ["do", "app.verb"], with --person when it calls a contact's app.
func SolEffect(args []string) Effect {
	flags, rest := operands(args, "--person", "--device", "--to", "--with", "--port", "--dir")
	if len(rest) == 0 {
		return EffectRead
	}
	if hasFlag(flags, "--person", "--to", "--with", "-person", "-to", "-with") {
		return EffectExternal
	}
	if rest[0] == "do" && len(rest) > 1 {
		_, verb, _ := strings.Cut(rest[1], ".")
		return solVerb(verb)
	}
	if len(args) == 2 && args[0] == "theme" && args[1] == "settings" {
		return EffectRead // it shows them
	}
	if e, ok := solCLI[strings.Join(rest[:min(2, len(rest))], " ")]; ok {
		return e
	}
	if e, ok := solCLI[rest[0]]; ok && (len(rest) == 1 || e != EffectRead) {
		return e
	}
	if e := solVerb(rest[0]); e != EffectChange || len(rest) == 1 {
		return e
	}
	return solVerb(rest[1])
}
