export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin
cd /home/quannt39/.t3/worktrees/w9s/cov4-auth-a
git log --oneline | head -1
go test -race -coverprofile=/tmp/cov4go/auth-a/c.out ./internal/auth/ 2>&1 | tail -5
go tool cover -func=/tmp/cov4go/auth-a/c.out | grep -E '/(admin|attempts|cli|device|enrolllink|groups|groups_admin|guard|guard_admin|handler|hashqueue|limits)\.go:' | grep -v 100.0%
echo ---
grep -E '/(admin|attempts|cli|device|enrolllink|groups|groups_admin|guard|guard_admin|handler|hashqueue|limits)\.go:' /tmp/cov4go/auth-a/c.out | grep ' 0$' | sed 's|.*/auth/||'
