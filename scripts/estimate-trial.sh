#!/usr/bin/env bash
# Run the same fixtures during warmup and on each GitHub Actions shard.
set -euo pipefail

index=$1
mapfile -t files < mine.txt
(( ${#files[@]} > 0 ))

case "$PWD" in
	*/pytest)
		python3 -m venv venv
		venv/bin/pip install --quiet "pytest==$(cat version)"
		start=$(date +%s%3N)
		venv/bin/pytest -q -o junit_family=xunit1 --junitxml=report.xml -- "${files[@]}"
		../bunpo record --index "$index" report.xml
		;;
	*/playwright)
		npm install --no-save --ignore-scripts --no-audit --no-fund "@playwright/test@$(cat version)"
		start=$(date +%s%3N)
		PLAYWRIGHT_JUNIT_OUTPUT_NAME=report.xml node_modules/.bin/playwright test \
			--workers=2 --reporter=list,junit "${files[@]}"
		../bunpo record --index "$index" --file-from classname --path-prefix tests report.xml
		;;
	*) exit 1 ;;
esac
echo "- ${PWD##*/} runner and record took $(( $(date +%s%3N) - start )) ms for ${#files[@]} files." | tee -a "$GITHUB_STEP_SUMMARY"
