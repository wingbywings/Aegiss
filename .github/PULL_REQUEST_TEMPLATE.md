## Summary

<!-- Describe what this PR changes and why. -->

## Type of Change

- [ ] Bug fix
- [ ] New feature / enhancement
- [ ] Security hardening
- [ ] Documentation / CI / release

## Verification

- [ ] `go vet ./...`
- [ ] `go test -race -count=1 ./...`
- [ ] `cd web && npm run check && npx tsc --noEmit && npm run test:i18n && npm run test:utils`
- [ ] `./scripts/deploy_test.sh` (if deployment scripts changed)
- [ ] Updated `README.md`, `README_EN.md`, and `CHANGELOG.md` (if user-facing behavior or config changed)

## License

By submitting this pull request, I confirm that my contributions are licensed under the **GNU Affero General Public License v3.0 (AGPL-3.0)**.
