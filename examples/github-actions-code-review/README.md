# Review a pull request with GitHub Actions

This example reviews a pull request diff with Comanda and DeepSeek Flash, then
saves the Markdown review as a workflow artifact.

## Set up and run

1. Copy `code-review.yml` to `.github/workflows/comanda-code-review.yml` and
   `review.yaml` to `.github/comanda/review.yaml` in your repository. Commit
   both files to the default branch. Enable Actions if you are using a fork.
2. Add `DEEPSEEK_API_KEY` under **Settings → Secrets and variables → Actions**.
   Use a DeepSeek API key with access to `deepseek-flash`.
3. Open **Actions → Comanda code review → Run workflow**. Select the default
   branch and enter a pull request number from this repository.
4. Download `comanda-review` from the completed run to read `review.md`.

## Permissions and model setup

The built-in `GITHUB_TOKEN` uses `contents: read` to check out the default
branch and `pull-requests: read` to fetch the diff. The workflow reads the PR
diff as input and never executes code from the PR. Only the review step receives
the model secret. It writes the Comanda configuration to a private temporary
file and removes it when the step exits.

To use another DeepSeek model, change `model` in `.github/comanda/review.yaml`
and the model name in the workflow's `Generate review report` step. For another
provider, change the provider configuration and the repository secret used by
that step as well.

This is a starting point for advisory reviews. Only run it on diffs you are
allowed to send to the configured model provider. Keep human review and your
usual CI checks in place.
