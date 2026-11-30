#!/bin/sh

# clean-low-count-domains.sh
#
# Lists domains with fewer than N saved pages, then prompts the user
# to remove all pages from those domains.
#
# Usage: ./clean-low-count-domains.sh [threshold]
#   threshold - minimum page count (default: 40, domains with fewer are targeted)
#
# Requires: nogon (built from this repository)

set -e

BASE_DIR="$(dirname -- "$(readlink -f -- "$0")")"
THRESHOLD="${1:-40}"

# Validate threshold
if ! [ "$THRESHOLD" -gt 0 ] 2>/dev/null; then
    printf 'Error: threshold must be a positive integer, got "%s"\n' "$1" >&2
    exit 1
fi

# Check that nogon is available
if ! command -v nogon >/dev/null 2>&1; then
    printf 'Error: nogon not found in PATH. Build it first:\n  cd %s && go build\n' "$BASE_DIR" >&2
    exit 1
fi

# Fetch all indexed URLs. nogon list-urls outputs one URL per line.
URL_LIST="$(nogon list-urls 2>/dev/null)" || {
    printf 'Error: failed to list URLs. Is nogon running?\n' >&2
    exit 1
}

# Count pages per domain using awk.
# We parse domains from various URL schemes (http, https, file).
EVAL_OUTPUT="$(printf '%s\n' "$URL_LIST" | awk -v threshold="$THRESHOLD" '
    /^[[:space:]]*$/ { next }
    {
        # Extract domain (host) from URL
        url = $0
        domain = ""

        # Remove scheme prefix
        gsub(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//, "", url)

        # Extract host portion (up to first /, ?, or #)
        split(url, parts, /[/?#]/)
        host = parts[1]

        # Remove port suffix
        gsub(/:[0-9]+$/, "", host)

        # Remove trailing dot
        gsub(/\.$/, "", host)

        # Remove leading @ (for URLs like ftp://user@host)
        gsub(/^.*@/, "", host)

        # Validate it looks like a domain (contains a dot or is "localhost")
        if (host == "" || host !~ /\./ && host != "localhost") {
            next
        }

        # Normalise to lowercase
        host = tolower(host)
        count[host]++
    }
    END {
        # Filter by threshold (< threshold pages)
        n = 0
        for (d in count) {
            if (count[d] < threshold) {
                domains[n] = d
                cnts[n] = count[d]
                n++
            }
        }

        # Sort by count descending
        for (i = 0; i < n; i++) {
            for (j = i + 1; j < n; j++) {
                if (cnts[i] < cnts[j]) {
                    tmpd = domains[i]; domains[i] = domains[j]; domains[j] = tmpd
                    tmpc = cnts[i];    cnts[i] = cnts[j];    cnts[j] = tmpc
                }
            }
        }

        # Print header marker so we can split in shell
        printf "DOMAIN_COUNT=%d\n", n

        # Output all domains with counts (tab-separated)
        for (i = 0; i < n; i++) {
            printf "%d\t%s\n", cnts[i], domains[i]
        }
    }
')"

# Extract total count and domain data
TOTAL_LOW="$(printf '%s\n' "$EVAL_OUTPUT" | grep '^DOMAIN_COUNT=' | sed 's/^DOMAIN_COUNT=//')"
LOW_DOMAINS_DATA="$(printf '%s\n' "$EVAL_OUTPUT" | grep -v '^DOMAIN_COUNT=')"

if [ -z "$TOTAL_LOW" ] || [ "$TOTAL_LOW" -eq 0 ]; then
    printf 'All domains have at least %d pages. Nothing to clean.\n' "$THRESHOLD"
    exit 0
fi

# Show up to 20 most populated low-count domains
MAX_SHOW=20

printf 'Domains with fewer than %d pages (showing up to %d):\n' "$THRESHOLD" "$MAX_SHOW"
printf '========================================================\n'

# Use a here-doc to avoid subshell scoping issues
i=0
printf '%s\n' "$LOW_DOMAINS_DATA" | while IFS='	' read -r cnt domain; do
    if [ "$i" -lt "$MAX_SHOW" ]; then
        printf '  %-5d %s\n' "$cnt" "$domain"
        i=$((i + 1))
    fi
done

# Count how many were shown
SHOWN="$(printf '%s\n' "$LOW_DOMAINS_DATA" | head -n "$MAX_SHOW" | wc -l | tr -d ' ')"
OMITTED="$((TOTAL_LOW - SHOWN))"

if [ "$OMITTED" -gt 0 ]; then
    printf '\n  ... %d more domain(s) omitted\n' "$OMITTED"
fi

# Compute total pages that would be deleted
TOTAL_PAGES="$(printf '%s\n' "$LOW_DOMAINS_DATA" | awk '{s+=$1} END {print s}')"

printf '\n'
printf 'Found %d domain(s) with a total of %d page(s) below the threshold of %d.\n' "$TOTAL_LOW" "$TOTAL_PAGES" "$THRESHOLD"
printf '\n'

# Prompt once
printf 'Remove all pages from these %d domain(s)? (y/N): ' "$TOTAL_LOW"
read -r CONFIRM

case "$CONFIRM" in
    [yY]|[yY][eE][sS])
        printf 'Removing pages from low-count domains...\n'
        printf '%s\n' "$LOW_DOMAINS_DATA" | while IFS='	' read -r cnt domain; do
            printf '  %s (%d pages)... ' "$domain" "$cnt"
            nogon delete --yes "domain:${domain}" 2>&1
            printf 'done.\n'
        done
        printf '\nAll done.\n'
        ;;
    *)
        printf 'Cancelled.\n'
        exit 0
        ;;
esac