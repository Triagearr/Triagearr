// Product names for the kind identifiers the API uses.
const LABELS: Record<string, string> = {
  sonarr: "Sonarr",
  radarr: "Radarr",
  lidarr: "Lidarr",
  whisparr_v2: "Whisparr v2",
  whisparr_v3: "Whisparr v3",
  qbittorrent: "qBittorrent",
};

export const kindLabel = (kind: string): string => LABELS[kind] ?? kind;
