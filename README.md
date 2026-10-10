# codeview

codeview is a local web viewer for the source code in your own git repositories. It shows the files on disk, uncommitted edits included. It has no editor, so a read cannot change a file.

codeview is in early development. The server, the repository discovery and the file view work. The path finder, the file tree and the systemd unit do not exist yet.

## Scope of the first version

1. A fuzzy path finder across all repositories.
2. A persistent file tree that loads each directory when you open it.
3. A file view with syntax highlighting, rendered on the server.
4. A URL for each file and each line.

## Configure

codeview reads `~/.config/codeview/config.json`. The `-config` flag gives another path.

```json
{
  "roots": ["~/code/incubator", "~/code/hobby"],
  "listen": "127.0.0.1:7810"
}
```

1. `roots` is a list of directories. codeview finds the git repositories below them. Use an absolute path or a path that starts with `~/`.
2. `listen` is optional. The default is `127.0.0.1:7810`. codeview accepts a loopback IP address only.

Name only directories that hold personal repositories. codeview shows each repository below a root.

## Run

```
go run ./cmd/codeview
```

Then open `http://127.0.0.1:7810/`.

## URLs

The URL path of a file is `/file:` and then its absolute path. A line is `#L42`, and a range is `#L42-L60`.

```
http://127.0.0.1:7810/file:/home/you/code/app/main.go#L42
```

These pasted forms redirect to the form above:

1. A path that ends in `:42`, `:42:7` or `:42:7:`, as a compiler or grep prints it.
2. A path that starts with `~/`.
3. A `file://` URI, for example `/file:///home/you/code/app/main.go`.

A path outside the repositories below the roots returns 404.

## Test

```
go test ./...
```
