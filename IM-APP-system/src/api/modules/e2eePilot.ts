import http from "@/api";

export interface PilotAccount {
  userId: string;
  fingerprint: string;
}

export interface EncryptionPilot {
  enabled: boolean;
  accounts: PilotAccount[];
}

const path = "/admin/v1/e2ee/pilot";

export const getEncryptionPilot = () => http.get<EncryptionPilot>(path, undefined, { loading: false });

export const saveEncryptionPilot = (body: EncryptionPilot & { reason: string }) =>
  http.post<EncryptionPilot>(path, body, { loading: false });
