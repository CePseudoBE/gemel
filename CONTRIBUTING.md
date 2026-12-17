# Contributing to Gemel

Thanks for your interest. This page explains how to propose a change.

## Before you start

- **Open an issue first** for any feature or new dependency, so we agree on the approach
  before you write code. Small bug fixes and docs can go straight to a PR.
- Read [docs/architecture.md](docs/architecture.md) and [AGENTS.md](AGENTS.md).
  The dependency rules are checked by CI; a PR that breaks them cannot be merged.

## Development

Install [lefthook](https://lefthook.dev) and [gitleaks](https://github.com/gitleaks/gitleaks) with your
package manager first (`brew install lefthook gitleaks`, or on Windows
`winget install evilmartians.lefthook Gitleaks.Gitleaks`). Then:

```bash
make tools   # installs golangci-lint, govulncheck, benchstat and the git hooks
make check   # build, lint and unit tests: must pass before every PR
make test-integration   # needs Docker, and Chrome for the viewer
```

- Write tests first for logic in `core`.
- A new adapter must pass its port's contract suite (for example `store/storetest`).
  Never modify a suite to make an adapter pass; open an issue if you think the suite is wrong.
- Performance claims need benchmark numbers (`make bench` and benchstat).

### Updating three.js

The 3D view ships three.js as one committed file, `internal/web/three.js`: its license, then a bundle. Node.js is only
needed to update it. In an empty folder, run `npm install three@<version>` and write `entry.js`:

```js
export {
  AmbientLight, Box3, Box3Helper, Color, DirectionalLight, DoubleSide, MeshStandardMaterial, PerspectiveCamera, Raycaster,
  Scene, Vector2, Vector3, WebGLRenderer,
} from "three";
export { GLTFLoader } from "three/addons/loaders/GLTFLoader.js";
export { OrbitControls } from "three/addons/controls/OrbitControls.js";
```

Bundle it with `npx esbuild entry.js --bundle --minify --format=esm --legal-comments=none --outfile=bundle.js`. Put the
first comment of the current `three.js`, with the new version and the license of the package, in front of `bundle.js`.

## Commits and sign-off

- Use [Conventional Commits](https://www.conventionalcommits.org/): `feat(core): add EntityID`.
- Sign off every commit with `git commit -s`. This certifies the
  [Developer Certificate of Origin](https://developercertificate.org/): you wrote the change
  or have the right to submit it under the project's license.

## Releasing (maintainers)

1. Give the version a dated entry in `CHANGELOG.md`, update the image tag in `README.md`, and merge to `main`.
2. Push the tag: `git tag -a v1.0.0 -m v1.0.0 && git push origin v1.0.0`. The release workflow runs the CI checks,
   then writes a draft release with the archives and pushes the image to `ghcr.io/cepseudobe/gemel`.
3. Read the draft on GitHub and publish it.

## AI-assisted contributions

You may use AI coding tools. You remain the author and are fully accountable for what you submit.

1. **Understand everything you submit.** You must be able to explain every line in review.
2. **Keep a human in the loop.** Agents may not open issues, PRs or comments on their own;
   such contributions are closed.
3. **Same bar as any code.** `make check` passes, contract suites are untouched, architecture
   rules are respected, core logic is tested first.
4. **Small and focused.** One logical change per PR.
5. **Good first issues are for people.** Please don't use AI tools on issues labelled
   `good first issue`; they exist for people learning the codebase.
6. **No AI trailers.** Don't add `Co-authored-by`, `Assisted-by` or tool footers. Your
   `Signed-off-by` is your personal certification, even when a tool runs the commit for you.
7. **Disclosure.** If a tool generated a large part of the PR, say so in one sentence in the
   description.
8. **Licensing.** Don't submit output you believe reproduces code under an incompatible license.

[AGENTS.md](AGENTS.md) gives your tools the project's conventions.

The maintainers also use AI tools, under the same review and test bar.
