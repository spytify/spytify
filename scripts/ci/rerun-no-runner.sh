#!/usr/bin/env bash
# Once a ci run is over, runs again the jobs that no GitHub runner picked
# up, when they are all it lost: GitHub cancels such a job with "The job was
# not acquired by Runner of type hosted even after multiple attempts". A run
# gets three attempts more at most, and only while its commit is the head of
# its open pull request or of its branch.
#
# RUN and ATTEMPT name the run's attempt; gh reads GH_REPO and GH_TOKEN.
# DRY_RUN=1 says what it would do, whatever the run is doing now.
set -euo pipefail

last=4 # the first attempt and three more
if [ "$ATTEMPT" -ge "$last" ]; then
  echo "attempt $ATTEMPT of $last: not run again"
  exit 0
fi
run=$(gh api "repos/$GH_REPO/actions/runs/$RUN" \
  --jq '[.status, .run_attempt, .event, .head_branch // "-", .head_repository.full_name // "-", .head_sha] | @tsv')
IFS=$'\t' read -r status attempt event branch repo sha <<<"$run"
# Someone may have run it again already.
if [ -z "${DRY_RUN:-}" ] && [ "$status attempt $attempt" != "completed attempt $ATTEMPT" ]; then
  echo "the run is $status attempt $attempt now: not run again"
  exit 0
fi

# A run of an older commit, or of a closed pull request, checks nothing
# anyone waits for. Started again, it would also join ci.yml's concurrency
# group: on a pull request it would cancel the run of the newer commit, and
# on main take its place while it waits for the run under way.
if [ "$event" = pull_request ]; then
  heads=$(gh api -X GET "repos/$GH_REPO/pulls" -f state=open -f head="${repo%%/*}:$branch" --jq '.[].head.sha')
  if [ -z "$heads" ]; then
    echo "no open pull request from $branch: not run again"
    exit 0
  fi
else
  # A merge queue entry's branch is deleted once the entry is over.
  heads=$(gh api "repos/$GH_REPO/commits/$branch" --jq .sha 2>/dev/null || true)
fi
if ! grep -qxF "$sha" <<<"$heads"; then
  echo "${sha:0:7} is no longer the head of $branch: not run again"
  exit 0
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
