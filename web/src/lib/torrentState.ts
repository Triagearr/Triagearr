import { m } from "@/paraglide/messages";

// qBittorrent's raw states, folded into what the operator needs to know.
// Unknown states display as-is.
const LABELS: Record<string, () => string> = {
  uploading: m.torrent_state_seeding,
  forcedUP: m.torrent_state_seeding,
  stalledUP: m.torrent_state_idle,
  queuedUP: m.torrent_state_queued,
  queuedDL: m.torrent_state_queued,
  pausedUP: m.torrent_state_stopped,
  pausedDL: m.torrent_state_stopped,
  stoppedUP: m.torrent_state_stopped,
  stoppedDL: m.torrent_state_stopped,
  downloading: m.torrent_state_downloading,
  forcedDL: m.torrent_state_downloading,
  stalledDL: m.torrent_state_downloading,
  metaDL: m.torrent_state_downloading,
  forcedMetaDL: m.torrent_state_downloading,
  allocating: m.torrent_state_downloading,
  checkingUP: m.torrent_state_checking,
  checkingDL: m.torrent_state_checking,
  checkingResumeData: m.torrent_state_checking,
  moving: m.torrent_state_moving,
  error: m.torrent_state_error,
  missingFiles: m.torrent_state_missing_files,
};

export const torrentStateLabel = (state: string): string => (LABELS[state] ?? (() => state))();
