import {
  type PageData,
  type PageState,
  extractPageData,
  extractPageState,
  getPageURL,
  registerResultExtractor,
} from '../modules/extract';

const minimumUpdateInterval = 30 * 1000;
const maximumPollInterval = 5 * 60 * 1000;
const maximumIndexingDelay = 24 * 60 * 60 * 1000;
const previewCheckInterval = 5 * 60 * 1000;
const navigationDebounce = 1000;
const supportedContentTypes = new Set(['text/html', 'application/xhtml+xml', 'text/plain']);
const challengePollInterval = 2000;
const challengeSelectors = [
  // cloudflare
  '[name="cf-turnstile-response"]', 'script[src^="https://challenges.cloudflare.com/turnstile/"]',
  // anubis
  'script[id^="anubis_"]',
  // stackexchange
  'script[src^="/cdn-cgi/challenge-platform"]',
  // gandalf
  'form[method="post"][action="/_challenge"][name="challenge"] input[name="ip"]',
];

type PageSnapshot = { state: PageState; data: PageData };
type SubmissionResponse = { status?: string; status_code?: number; error?: string };

let previous: PageSnapshot | null = null;
let pendingHiddenSnapshot: PageSnapshot | null = null;
let lastSubmissionAt = -Infinity;
let lastCaptureAt = -Infinity;
let lastPreviewCheckAt = -Infinity;
let pollInterval = minimumUpdateInterval;
let updateTimer: ReturnType<typeof setTimeout> | null = null;
let skippedUrl: string | null = null;
let started = false;
let pageLeaving = false;
let submissionNumber = 0;
let challengeDetected = false;
let indexingDelayMs = 0;
let readStartedAt: number | null = null;
let readElapsedMs = 0;

function parseIndexingDelay(value: unknown): number {
  const seconds = Number(value);
  if (!Number.isFinite(seconds) || seconds <= 0) return 0;
  return Math.min(Math.round(seconds * 1000), maximumIndexingDelay);
}

// The delay counts only time the page is actually visible, so a tab opened in
// the background does not index before it has been read.
function startReadTimer() {
  readElapsedMs = 0;
  readStartedAt = document.hidden ? null : Date.now();
}

function syncReadTimer() {
  if (readStartedAt !== null) {
    readElapsedMs += Date.now() - readStartedAt;
    readStartedAt = null;
  }
  if (!document.hidden) readStartedAt = Date.now();
}

function delayRemaining(): number {
  if (indexingDelayMs <= 0) return 0;
  const elapsed = readElapsedMs + (readStartedAt !== null ? Date.now() - readStartedAt : 0);
  return Math.max(0, indexingDelayMs - elapsed);
}

function loadIndexingDelay(callback: () => void) {
  let storage: typeof chrome.storage.local | undefined;
  try {
    storage = chrome.storage?.local;
  } catch (_) {
    storage = undefined;
  }
  if (!storage) {
    callback();
    return;
  }
  try {
    storage.get(['indexingDelay'], (data) => {
      indexingDelayMs = parseIndexingDelay(data?.indexingDelay);
      callback();
    });
  } catch (_) {
    callback();
  }
}

function isContextValid(): boolean {
  try {
    return !!chrome.runtime.id;
  } catch (_) {
    return false;
  }
}

function isSupportedPage(): boolean {
  return supportedContentTypes.has(document.contentType.split(';', 1)[0].trim().toLowerCase());
}

function isBotChallengePage(): boolean {
  return challengeSelectors.some((s) => document.querySelector(s));
}

function clearUpdateTimer() {
  if (updateTimer !== null) {
    clearTimeout(updateTimer);
    updateTimer = null;
  }
}

function cooldown(): number {
  return Math.max(0, lastSubmissionAt + minimumUpdateInterval - Date.now());
}

function scheduleUpdate(delay: number) {
  clearUpdateTimer();
  if (pageLeaving || document.hidden || !isContextValid()) return;
  updateTimer = setTimeout(
    update,
    Math.max(
      delay,
      cooldown(),
      lastCaptureAt + minimumUpdateInterval - Date.now(),
      delayRemaining(),
    ),
  );
}

function stateChanged(state: PageState): boolean {
  return (
    !previous ||
    state.url !== previous.state.url ||
    state.text !== previous.state.text ||
    state.title !== previous.state.title ||
    state.faviconURL !== previous.state.faviconURL ||
    state.metadata !== previous.state.metadata
  );
}

function capture(checkPreview = false): PageSnapshot | null {
  if (!isSupportedPage()) return null;
  const url = getPageURL();
  if (url === skippedUrl) return null;
  skippedUrl = null;

  if (isBotChallengePage()) {
    challengeDetected = true;
    return null;
  }

  lastCaptureAt = Date.now();
  const state = extractPageState();
  const changed = stateChanged(state);
  if (!changed && !checkPreview && Date.now() - lastPreviewCheckAt < previewCheckInterval) {
    return null;
  }
  const data = extractPageData(state);
  lastPreviewCheckAt = Date.now();
  return changed || data.html !== previous?.data.html ? { state, data } : null;
}

function submit(
  snapshot: PageSnapshot,
  manual = false,
  sendResponse?: (response: SubmissionResponse) => void,
) {
  previous = snapshot;
  lastSubmissionAt = Date.now();
  pollInterval = minimumUpdateInterval;
  const number = ++submissionNumber;
  const message = manual
    ? { pageData: snapshot.data, action: 'reindex' }
    : { pageData: snapshot.data };
  chrome.runtime.sendMessage(message, (response: SubmissionResponse | undefined) => {
    // A delayed reply must not mark a newer page or manual submission as skipped.
    if (number === submissionNumber) {
      if (response?.status_code === 406) {
        skippedUrl = snapshot.state.url;
      } else if (
        !response ||
        response.error ||
        response.status_code === 429 ||
        (response.status_code !== undefined && response.status_code >= 500)
      ) {
        // Retry from a fresh snapshot at the next scheduled check.
        previous = null;
      }
    }
    sendResponse?.(response ?? { error: 'No response from background' });
  });
}

function update() {
  updateTimer = null;
  if (pageLeaving || document.hidden || !isContextValid()) return;
  const remaining = delayRemaining();
  if (remaining > 0) {
    scheduleUpdate(remaining);
    return;
  }
  try {
    const snapshot = capture();
    if (snapshot) {
      challengeDetected = false;
      submit(snapshot);
    } else if (challengeDetected) {
      pollInterval = challengePollInterval;
    } else {
      pollInterval = Math.min(pollInterval * 2, maximumPollInterval);
    }
  } catch (error) {
    console.log('failed to extract page data:', error);
  }
  const previewDelay = Math.max(
    minimumUpdateInterval,
    lastPreviewCheckAt + previewCheckInterval - Date.now(),
  );
  scheduleUpdate(Math.min(pollInterval, previewDelay));
}

function enableMonitoring() {
  if (started) return;
  started = true;
  registerResultExtractor(window, (result) => {
    if (isContextValid()) chrome.runtime.sendMessage({ resultData: result });
  });
}

// Unsuccessful HTTP responses are filtered out by the background script, which
// tracks main frame response statuses via chrome.webRequest. The content script
// cannot do it itself: PerformanceNavigationTiming.responseStatus is only
// implemented by Chromium and by Firefox since 140.
function start() {
  if (started || !isContextValid() || !isSupportedPage()) return;
  enableMonitoring();
  startReadTimer();
  loadIndexingDelay(() => scheduleUpdate(0));
}

if (document.readyState === 'complete') {
  start();
} else {
  window.addEventListener('load', start, { once: true });
}

if (typeof window.navigation !== 'undefined') {
  window.navigation.addEventListener('navigatesuccess', () => {
    if (!started || pageLeaving || document.hidden) return;
    pollInterval = minimumUpdateInterval;
    scheduleUpdate(navigationDebounce);
  });
}

document.addEventListener('visibilitychange', () => {
  if (!started || pageLeaving || !isContextValid()) return;
  syncReadTimer();
  clearUpdateTimer();
  pendingHiddenSnapshot = null;
  if (!document.hidden) {
    pollInterval = minimumUpdateInterval;
    scheduleUpdate(navigationDebounce);
    return;
  }
  // Capture once on hiding. A delayed send retains that snapshot without
  // polling or reading the DOM again while the tab is hidden.
  if (!previous) return;
  try {
    pendingHiddenSnapshot = capture(true);
  } catch (error) {
    console.log('failed to extract page data:', error);
    return;
  }
  if (!pendingHiddenSnapshot) return;
  const flush = () => {
    updateTimer = null;
    const snapshot = pendingHiddenSnapshot;
    pendingHiddenSnapshot = null;
    if (
      snapshot &&
      delayRemaining() === 0 &&
      snapshot.state.url !== skippedUrl &&
      isContextValid()
    )
      submit(snapshot);
  };
  if (cooldown() === 0) flush();
  else updateTimer = setTimeout(flush, cooldown());
});

window.addEventListener('pagehide', () => {
  pageLeaving = true;
  clearUpdateTimer();
  let snapshot = pendingHiddenSnapshot;
  pendingHiddenSnapshot = null;
  if (!started || !isContextValid() || lastCaptureAt === -Infinity) return;
  try {
    // Read the latest state in case it changed after the tab became hidden.
    // If it reverted to the previous submission, discard the pending snapshot.
    snapshot = capture(true);
  } catch (error) {
    console.log('failed to extract final page data:', error);
  }
  // Hand the snapshot to the background process before this context disappears.
  // Closing or navigating away is an exception to the automatic update interval,
  // but not to the indexing delay: a page that was not read long enough is not
  // indexed at all.
  if (snapshot && snapshot.state.url !== skippedUrl && delayRemaining() === 0) submit(snapshot);
});

window.addEventListener('pageshow', (event) => {
  if (!event.persisted) return;
  pageLeaving = false;
  if (started) {
    syncReadTimer();
    pollInterval = minimumUpdateInterval;
    scheduleUpdate(navigationDebounce);
  }
});

try {
  chrome.storage?.onChanged?.addListener((changes, area) => {
    if (area !== 'local' || !('indexingDelay' in changes)) return;
    indexingDelayMs = parseIndexingDelay(changes.indexingDelay.newValue);
    if (started && !pageLeaving && !document.hidden) {
      pollInterval = minimumUpdateInterval;
      scheduleUpdate(navigationDebounce);
    }
  });
} catch (_) {}

chrome.runtime.onMessage.addListener((request, sender, sendResponse) => {
  if (!request) return;
  if (request.error) {
    alert(request.error);
    return;
  }
  if (request.action === 'getPageURL') {
    if (isContextValid() && isSupportedPage()) sendResponse({ url: getPageURL() });
    return;
  }
  if (request.action !== 'reindex') return;
  if (!isContextValid()) return;
  if (!isSupportedPage()) {
    sendResponse({ status: 'unsupported_content_type', content_type: document.contentType });
    return;
  }
  clearUpdateTimer();
  pendingHiddenSnapshot = null;
  skippedUrl = null;
  try {
    if (isBotChallengePage()) {
      sendResponse({ status: 'challenge_detected' });
      scheduleUpdate(challengePollInterval);
      return true;
    }
    lastCaptureAt = Date.now();
    const state = extractPageState();
    const data = extractPageData(state);
    lastPreviewCheckAt = Date.now();
    submit({ state, data }, true, sendResponse);
    enableMonitoring();
    scheduleUpdate(minimumUpdateInterval);
  } catch (error) {
    sendResponse({ error: error instanceof Error ? error.message : String(error) });
    scheduleUpdate(minimumUpdateInterval);
  }
  return true;
});
