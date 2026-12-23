#!/usr/bin/env bash
# Once a ci run is over, runs again the jobs that no GitHub runner picked
# up, when they are all it lost: GitHub cancels such a job with "The job was
# not acquired by Runner of type hosted even after multiple attempts". A run
# gets three attempts more at most, and none once a newer run of its branch
# or pull request exists.
#
# RUN and ATTEMPT name the run's attempt; gh reads GH_REPO and GH_TOKEN.
# DRY_RUN=1 says what it would do, whatever the run is doing now.
set -euo pipefail

last=4 # the first attempt and three more
if [ "$ATTEMPT" -ge "$last" ]; then
  echo "attempt $ATTEMPT of $last: not run again"
  exit 0
fi
if [ -z "${DRY_RUN:-}" ]; then
  # Someone may have run it again already.
  now=$(gh api "repos/$GH_REPO/actions/runs/$RUN" --jq '"\(.status) attempt \(.run_attempt)"')
  if [ "$now" != "completed attempt $ATTEMPT" ]; then
    echo "the run is $now now: not run again"
    exit 0
  fi
fi

jobs=$(gh api "repos/$GH_REPO/actions/runs/$RUN/attempts/$ATTEMPT/jobs?per_page=100" \
  --jq '.jobs[] | select(.conclusion != "success" and .conclusion != "skipped" and .conclusion != "neutral") | [.id, .name, .conclusion, (.steps | length)] | @tsv')
lost=0
while IFS=$'\t' read -r id name conclusion steps; do
  [ -n "$id" ] || continue
  if [ "$conclusion" != cancelled ] || [ "$steps" != 0 ]; then
    echo "$name: $conclusion; the run is not run again"
    exit 0
  fi
  notes=$(gh api "repos/$GH_REPO/check-runs/$id/annotations" --jq '.[].message')
  if ! grep -q 'was not acquired by Runner' <<<"$notes"; then
    echo "$name: cancelled, not for want of a runner; the run is not run again"
    exit 0
  fi
  echo "$name: no runner picked it up"
  lost=$((lost + 1))
done <<<"$jobs"

if [ "$lost" = 0 ]; then
  echo "no job to run again"
  exit 0
fi

# A newer run of the same branch or pull request replaces this one, and
# shares its concurrency group in ci.yml: this one run again would cancel
# that newer run on a pull request, and take its place on main while it
# waits for the run under way.
run=$(gh api "repos/$GH_REPO/actions/runs/$RUN" \
  --jq '[.workflow_id, .event, .head_branch // "-", .head_repository.full_name // "-", .run_number] | @tsv')
IFS=$'\t' read -r workflow event branch repo number <<<"$run"
newer=$(gh api -X GET "repos/$GH_REPO/actions/workflows/$workflow/runs" -f event="$event" -f branch="$branch" -f per_page=100 \
  --jq "[.workflow_runs[] | select(.head_repository.full_name == \"$repo\" and .run_number > $number) | .run_number] | max // empty")
if [ -n "$newer" ]; then
  echo "run #$newer of $branch replaces run #$number: not run again"
  exit 0
fi

if [ -n "${DRY_RUN:-}" ]; then
  echo "would run $lost job(s) again, as attempt $((ATTEMPT + 1))"
  exit 0
fi
gh api -X POST "repos/$GH_REPO/actions/runs/$RUN/rerun-failed-jobs" > /dev/null
echo "ran $lost job(s) again, as attempt $((ATTEMPT + 1))"
