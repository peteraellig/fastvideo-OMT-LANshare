module fastvideo-update

go 1.27

require (
	github.com/jchv/go-webview2 v0.0.0-20260205173254-56598839c808
	golang.org/x/sys v0.47.0
)

require github.com/jchv/go-winloader v0.0.0-20250406163304-c1995be93bd1 // indirect

replace (
	golang.org/x/sys v0.0.0-20200810151505-1b9f1253b3ed => golang.org/x/sys v0.47.0
	golang.org/x/sys v0.0.0-20210218145245-beda7e5e158e => golang.org/x/sys v0.47.0
)
