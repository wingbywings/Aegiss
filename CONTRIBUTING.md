# Contributing to Aegiss

Thank you for your interest in contributing to Aegiss!

## Prerequisites

- **Go**: version specified in [`go.mod`](go.mod) (`1.26.10` or newer)
- **Node.js**: `24.x` and `npm`
- **PostgreSQL**: `16` (required only for integration tests in `db/runstore` and running the server)
- **Optional**: `rsync`, `zip`, `docker` (with Compose v2)

## Local Development

### 1. Build & Run

```bash
# Build static frontend and embed into the Go binary
./build.sh

# Or run the backend in development mode (ensures browser worker setup)
./dev.sh
```

### 2. Backend Checks & Tests

```bash
go vet ./...
go test -race -count=1 ./...
```

Database integration tests (`TestAegiss*`) require a dedicated, isolated PostgreSQL instance:

```bash
createdb aegiss_test
export AEGISS_INTEGRATION_DSN="postgresql://postgres:postgres@127.0.0.1:5432/aegiss_test?sslmode=disable"
go test -race -count=1 ./db/runstore
```

### 3. Frontend Checks & Tests

```bash
cd web
npm ci
npm run check         # Biome lint + format check (must pass with 0 errors)
npx tsc --noEmit      # TypeScript check
npm run test:i18n     # Console i18n coverage tests
npm run test:utils    # Frontend utility tests
npm run build:static  # Static export verification
```

If Biome reports formatting or import-order issues, run `npm run check:fix` inside `web/`.

### 4. Deployment Script Verification

```bash
bash -n update-restart.sh
./scripts/deploy_test.sh
```

## Pull Request Guidelines

1. Keep changes focused and well-scoped; preserve existing comments and documentation unless they become inaccurate.
2. Add or update unit/integration tests for bug fixes and new behaviors.
3. Update `README.md`, `README_EN.md`, and `CHANGELOG.md` when changing user-facing behavior, configuration flags, or deployment steps.
4. Ensure all CI checks (`go vet`, `go test -race`, `biome check`, `tsc`, frontend tests, `deploy_test.sh`) pass before requesting review.

## License

Aegiss is licensed under the **GNU Affero General Public License v3.0 (AGPL-3.0)**. By submitting a pull request, you agree that your contributions will be licensed under the same terms. See [`LICENSE`](LICENSE).
