import http from "@/api";

export interface OfficialAnnouncement {
  id: number;
  title: string;
  body: string;
  publishedAt: string;
  withdrawnAt: string | null;
}

export interface AnnouncementDraft {
  title: string;
  body: string;
  reason: string;
}

const base = "/admin/v1/official-announcements";

export function listOfficialAnnouncements(beforeId = 0) {
  return http.get<{ items: OfficialAnnouncement[]; nextBeforeId: number; pinned: boolean }>(base, { beforeId }, { loading: false });
}

export function publishOfficialAnnouncement(draft: AnnouncementDraft, idempotencyKey: string) {
  return http.post<{ id: number }>(`${base}/publish`, { ...draft, idempotencyKey }, { loading: false });
}

export function withdrawOfficialAnnouncement(id: number, reason: string) {
  return http.post<{ ok: boolean }>(`${base}/withdraw`, { id, reason }, { loading: false });
}

export function setOfficialAnnouncementsPinned(pinned: boolean) {
  return http.post<{ pinned: boolean }>(`${base}/pin`, { pinned }, { loading: false });
}
