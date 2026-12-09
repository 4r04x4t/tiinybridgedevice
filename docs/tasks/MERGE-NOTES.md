# Owner Merge Notes

## Branch scope

The implementation branch preserves the owner's tracked invariant documents in commits while leaving the primary checkout untouched. This note applies only to the local owner workflow; it is not an instruction to perform a merge now.

## Superseded uncommitted primary-checkout files

After review and backup, the owner may treat these uncommitted files in `/home/ot4/Documents/tiinylocalbridge` as superseded by this branch:

- `go-bridge/route_mode.go`
- `go-bridge/anthropic_adapter.go`
- `go-bridge/cli.go`
- `go-bridge/main.go`
- `go-bridge/main_test.go`
- `go-bridge/mcp.go`
- `go-bridge/telegram_ext.go`
- `CHANGELOG.md`
- The uncommitted `docs/tasks/*.md` drafts

## Owner-only merge steps

1. Confirm the three owner documents are already preserved byte-for-byte on the implementation branch and review their commit.
2. In the primary checkout, save/backup the listed uncommitted files and any uncommitted task drafts. Review the saved copies one final time.
3. Discard **only** those superseded uncommitted copies in the primary checkout; keep unrelated work and all tracked owner documents.
4. In the owner's normal Git workflow, fast-forward or merge the implementation branch into the primary checkout, resolving only genuine remaining differences.
5. Run `sh scripts/verify.sh 2>&1 | tail -n 40` and the tgcloud Node tests in the merged primary checkout.
6. Commit the merge result in the owner's normal workflow and retain a backup until live hardware checks are complete.

No push, force, rewrite, reset, stash, release, or primary-checkout merge was performed by the implementation agent.
