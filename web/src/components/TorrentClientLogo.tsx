import { KindLogo } from "@/components/KindLogo";

// TorrentClientLogo — SVG logo per torrent client. Mirrors ArrLogo so the *arr-
// connections and torrent-connections settings pages stay visually consistent.

const KNOWN_KINDS = ["qbittorrent"] as const;

const FALLBACK = {
  qbittorrent:  { bg: "#2F67BC", letter: "Q" },
};

export function TorrentClientLogo(props: { kind: string; size?: number }) {
  return <KindLogo {...props} knownKinds={KNOWN_KINDS} fallback={FALLBACK} />;
}
