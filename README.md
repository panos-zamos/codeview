# codeview

codeview is a local web viewer for the source code in your own git repositories. It shows the files on disk, uncommitted edits included. It has no editor, so a read cannot change a file.

codeview is in early development. The server, the repository discovery, the file view, the path finder, the file tree and the systemd user unit work.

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

Then open `http://127.0.0.1:7810/`. If the user service already uses port 7810, give a config file with another `listen` port.

## Install as a user service

A systemd user unit starts codeview when you log in, and starts it again after a crash. The unit file is `internal/install/codeview.service`. It starts `~/.local/bin/codeview` and reads the config file at its default path.

1. Make the config file. Name only directories that hold personal repositories. Each file below a root shows in codeview, also outside a repository.

   ```
   mkdir -p ~/.config/codeview
   printf '%s\n' '{"roots": ["~/code/incubator", "~/code/hobby"], "listen": "127.0.0.1:7810"}' > ~/.config/codeview/config.json
   ```

2. Build the binary.

   ```
   cd ~/code/incubator/codeview
   go build -o ~/.local/bin/codeview ./cmd/codeview
   ```

3. Install the unit, then enable and start it.

   ```
   mkdir -p ~/.config/systemd/user
   cp internal/install/codeview.service ~/.config/systemd/user/codeview.service
   systemctl --user daemon-reload
   systemctl --user enable --now codeview.service
   ```

4. Check that it runs. Then open `http://127.0.0.1:7810/` and bookmark it.

   ```
   systemctl --user status codeview.service
   journalctl --user -u codeview.service -n 50
   ```

To update codeview, run the `go build` command of step 2 again, then `systemctl --user restart codeview.service`.

If the config file is not valid or the port is in use, the start fails. systemd tries again every 5 seconds and stops after 5 failed starts in 60 seconds. Correct the cause, then run `systemctl --user reset-failed codeview.service` and `systemctl --user restart codeview.service`.

To remove the service, run `systemctl --user disable --now codeview.service` and delete `~/.config/systemd/user/codeview.service`.

## URLs

The URL path of a file is `/file:` and then its absolute path. A line is `#L42`, and a range is `#L42-L60`.

```
http://127.0.0.1:7810/file:/home/you/code/app/main.go#L42
```

These pasted forms redirect to the form above:

1. A path that ends in `:42`, `:42:7` or `:42:7:`, as a compiler or grep prints it.
2. A path that starts with `~/`.
3. A `file://` URI, for example `/file:///home/you/code/app/main.go`.

A directory URL opens the file tree with that directory at the top. When the directory holds a `README.md`, the directory page shows it below the entry count.

A path outside the configured roots returns 404.

## Use

1. Press `t` to find a file by a part of its path. Type the letters in order, for example `cvweb` for `codeview/internal/web/web.go`. Up and Down select a row, Enter opens it, and Escape closes the finder. The finder lists the files and the directories in the repositories, without the paths that `.gitignore` files ignore. A directory row ends with `/`, and Enter opens the directory page.
2. Click a directory name in the tree to open it. Click the grey arrow `→` after a directory name to put that directory at the top of the tree. Click `..` to move the top up one level.
3. Click a line number to select the line. Click a second line number with Shift to select a range. Click the number of the one selected line again to clear the selection.
4. Click "Copy path" to copy the file path. When a line is selected, the path ends in `:line`.
5. Back and forward return to the earlier file at its earlier scroll position.

A file larger than 1 MiB shows its size and no content.

## Test

```
go test ./...
```

The tests in `internal/web/browser_test.go` drive a headless Google Chrome or Chromium from `PATH`. Set `CODEVIEW_CHROME` to use another binary. With no browser, these tests skip.
