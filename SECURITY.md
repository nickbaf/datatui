# Security policy

## Supported versions

Only the latest release of datatui receives security fixes.

## Reporting a vulnerability

Please **do not** open a public issue for security problems.

Report them privately through GitHub's
[private vulnerability reporting](https://github.com/nickbaf/datatui/security/advisories/new).
Include what you found, how to reproduce it, and the version you tested.

You can expect an acknowledgement within a few days. Once a fix is ready it is
released and credited to you in the advisory, unless you prefer to stay anonymous.

## Scope

datatui reads log data that may come from untrusted programs. Things we
especially want to hear about:

- crashes, hangs or runaway memory use caused by crafted log lines;
- terminal escape sequences in log content that reach your terminal unescaped;
- the `ctrl+s` save feature writing somewhere other than the path you chose.

datatui never sends data over the network except to the Kubernetes API server
or Docker daemon you point it at.
