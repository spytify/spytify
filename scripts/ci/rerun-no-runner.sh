#!/usr/bin/env bash
# Once a ci run is over, runs again the jobs that no GitHub runner picked
# up, when they are all it lost: GitHub cancels such a job with "The job was
# not acquired by Runner of type hosted even after multiple attempts". A run
# gets three attempts more at most.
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
if [ -n "${DRY_RUN:-}" ]; then
  echo "would run $lost job(s) again, as attempt $((ATTEMPT + 1))"
  exit 0
fi
gh api -X POST "repos/$GH_REPO/actions/runs/$RUN/rerun-failed-jobs" > /dev/null
echo "ran $lost job(s) again, as attempt $((ATTEMPT + 1))"
