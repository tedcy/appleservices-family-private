# Build-only, version-checked patch. Never edits the Go module cache.
function New-StoreHTTPTraceBuildModule {
    param([string]$ProjectRoot)
    $pinned = 'v2.8.1-0.20261109170727-e0e2908dc866'
    $moduleJson = & go mod download -json "github.com/majd/ipatool/v2@$pinned"
    if ($LASTEXITCODE -ne 0) { throw 'Cannot prepare pinned Store dependency.' }
    $module = ($moduleJson -join "`n") | ConvertFrom-Json
    if ($module.Version -ne $pinned -or -not $module.Dir) { throw 'Unexpected Store dependency version.' }
    $selected = (& go list -m -f '{{.Version}}' github.com/majd/ipatool/v2)
    if ($LASTEXITCODE -ne 0 -or $selected -ne $pinned) { throw 'Store HTTP patch requires the pinned dependency version.' }
    $overlayDir = Join-Path $ProjectRoot '.cache\storeauth-http-build'
    New-Item -ItemType Directory -Path $overlayDir -Force | Out-Null
    $sourceDir = Join-Path $overlayDir 'ipatool'
    New-Item -ItemType Directory -Path $sourceDir -Force | Out-Null
    Copy-Item -Path (Join-Path $module.Dir '*') -Destination $sourceDir -Recurse -Force
    $utf8 = [Text.UTF8Encoding]::new($false)

    function Replace-StoreText([string]$Text, [string]$Before, [string]$After) {
        if (($Text.Split([string[]]@($Before), [StringSplitOptions]::None).Length - 1) -ne 1) {
            throw 'Pinned Store HTTP patch no longer matches; refusing an uninstrumented build.'
        }
        return $Text.Replace($Before, $After)
    }
    foreach ($relative in @('pkg/appstore/appstore.go', 'internal/store/backend.go', 'internal/storeauth/http_client.go')) {
        $original = Join-Path $module.Dir $relative
        $text = [IO.File]::ReadAllText($original).Replace("`r`n", "`n")
        if ($relative -eq 'pkg/appstore/appstore.go') {
            $text = Replace-StoreText $text 'type Args struct {' "type Args struct {`n`tWrapTransport func(gohttp.RoundTripper) gohttp.RoundTripper"
            $text = Replace-StoreText $text 'store.New(args.CookieJar, macAddress)' 'store.New(args.CookieJar, macAddress, args.WrapTransport)'
            $text = Replace-StoreText $text 'storeauth.NewHTTPClient(args.CookieJar)' 'storeauth.NewHTTPClient(args.CookieJar, args.WrapTransport)'
        } elseif ($relative -eq 'internal/store/backend.go') {
            $text = Replace-StoreText $text "type Backend struct {" "type Backend struct {`n`twrap func(http.RoundTripper) http.RoundTripper"
            $text = Replace-StoreText $text 'func New(jar http.CookieJar, macAddress func() (string, error)) *Backend {' 'func New(jar http.CookieJar, macAddress func() (string, error), wrappers ...func(http.RoundTripper) http.RoundTripper) *Backend {'
            $text = Replace-StoreText $text 'return &Backend{jar: jar, macAddress: macAddress, transport: transport, authTransport: authTransport}' "var wrap func(http.RoundTripper) http.RoundTripper`n`tif len(wrappers) > 0 { wrap = wrappers[0] }`n`treturn &Backend{jar: jar, macAddress: macAddress, transport: transport, authTransport: authTransport, wrap: wrap}"
            $text = Replace-StoreText $text 'client := &http.Client{Transport: transport, Timeout: timeout,' "var traced http.RoundTripper = transport`n`tif b.wrap != nil { traced = b.wrap(traced) }`n`tclient := &http.Client{Transport: traced, Timeout: timeout,"
        } else {
            $text = Replace-StoreText $text 'func NewHTTPClient(jar http.CookieJar) *http.Client {' 'func NewHTTPClient(jar http.CookieJar, wrappers ...func(http.RoundTripper) http.RoundTripper) *http.Client {'
            $text = Replace-StoreText $text "`treturn &http.Client{`n`t`tTransport: transport," "`tvar traced http.RoundTripper = transport`n`tif len(wrappers) > 0 && wrappers[0] != nil { traced = wrappers[0](traced) }`n`treturn &http.Client{`n`t`tTransport: traced,"
            # Root installation must retain access to the concrete transport.
            $text = Replace-StoreText $text 'transport, ok := client.Transport.(*http.Transport)' 'transport, ok := unwrapHTTPTransport(client.Transport).(*http.Transport)'
            $text = Replace-StoreText $text 'client.Transport = updated' 'if w, ok := client.Transport.(interface{ Rewrap(http.RoundTripper) http.RoundTripper }); ok { client.Transport = w.Rewrap(updated) } else { client.Transport = updated }'
            $text += "`nfunc unwrapHTTPTransport(t http.RoundTripper) http.RoundTripper {`n`tif u, ok := t.(interface{ Unwrap() http.RoundTripper }); ok { return u.Unwrap() }; return t`n}`n"
        }
        $patched = Join-Path $sourceDir $relative
        New-Item -ItemType Directory -Path ([IO.Path]::GetDirectoryName($patched)) -Force | Out-Null
        [IO.File]::SetAttributes($patched, [IO.FileAttributes]::Normal)
        [IO.File]::WriteAllText($patched, $text, $utf8)
    }
    $buildModule = Join-Path $overlayDir 'storeauth.mod'
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'go.mod') -Destination $buildModule -Force
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'go.sum') -Destination ([IO.Path]::ChangeExtension($buildModule, '.sum')) -Force
    & go mod edit -modfile $buildModule "-replace=github.com/majd/ipatool/v2=$sourceDir" "-replace=github.com/Laky-64/appleservices=$ProjectRoot"
    if ($LASTEXITCODE -ne 0) { throw 'Cannot prepare patched Store build module.' }
    return $buildModule
}
