import { useCallback, useEffect, useRef, useState } from 'react';
import type { RoomMember, RoomState, RoomWSMessage } from '../types';

export interface ControlPayload {
  action: 'play' | 'pause' | 'seek' | 'rate' | 'episode' | 'quality' | 'subtitle' | 'heartbeat';
  playing?: boolean;
  position_sec?: number;
  playback_rate?: number;
  episode_id?: number;
  preferred_resolution?: string;
  subtitle_key?: string;
}

interface UseRoomSyncOptions {
  roomId: string;
  enabled: boolean;
  onStateSync: (state: RoomState, serverTimeMs: number, operator?: string, action?: string) => void;
  onDissolved: (reason: string) => void;
  onErrorMsg: (msg: string) => void;
}

export function useRoomSync({
  roomId,
  enabled,
  onStateSync,
  onDissolved,
  onErrorMsg,
}: UseRoomSyncOptions) {
  const [connected, setConnected] = useState(false);
  const [rttMs, setRttMs] = useState<number | null>(null);
  const [role, setRole] = useState<'host' | 'member'>('member');
  const [members, setMembers] = useState<RoomMember[]>([]);
  const [allowMemberControl, setAllowMemberControl] = useState(true);
  const [maxMembers, setMaxMembers] = useState(5);

  const wsRef = useRef<WebSocket | null>(null);
  const clockOffsetRef = useRef(0);
  const stoppedRef = useRef(false);
  const retryTimerRef = useRef<number | null>(null);
  const pingTimerRef = useRef<number | null>(null);
  const attemptRef = useRef(0);

  const onStateSyncRef = useRef(onStateSync);
  const onDissolvedRef = useRef(onDissolved);
  const onErrorMsgRef = useRef(onErrorMsg);
  onStateSyncRef.current = onStateSync;
  onDissolvedRef.current = onDissolved;
  onErrorMsgRef.current = onErrorMsg;

  useEffect(() => {
    if (!enabled || !roomId) return;
    stoppedRef.current = false;

    const sendNTPPing = (ws: WebSocket) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'sync_ping', client_ts_ms: Date.now() }));
      }
    };

    const connect = () => {
      if (stoppedRef.current) return;
      const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
      const url = `${proto}//${window.location.host}/api/v1/rooms/${encodeURIComponent(roomId)}/ws`;
      const ws = new WebSocket(url);
      wsRef.current = ws;

      ws.onopen = () => {
        attemptRef.current = 0;
        setConnected(true);
        // 立即执行 NTP 时钟偏移校准，并每 30 秒复校一次
        sendNTPPing(ws);
        if (pingTimerRef.current !== null) window.clearInterval(pingTimerRef.current);
        pingTimerRef.current = window.setInterval(() => sendNTPPing(ws), 30000);
      };

      ws.onmessage = (ev) => {
        try {
          const msg = JSON.parse(ev.data) as RoomWSMessage;
          if (msg.type === 'sync_pong' && msg.client_ts_ms && msg.server_time_ms) {
            const now = Date.now();
            const rtt = Math.max(0, now - msg.client_ts_ms);
            clockOffsetRef.current = Math.round(msg.server_time_ms + rtt / 2 - now);
            setRttMs(rtt);
            return;
          }
          switch (msg.type) {
            case 'welcome':
              if (msg.server_time_ms && rttMs === null) {
                clockOffsetRef.current = msg.server_time_ms - Date.now();
              }
              if (msg.role) setRole(msg.role);
              if (msg.members) setMembers(msg.members);
              if (msg.max_members) setMaxMembers(msg.max_members);
              if (msg.state) {
                setAllowMemberControl(msg.state.allow_member_control);
                onStateSyncRef.current(msg.state, msg.server_time_ms || Date.now(), undefined, 'welcome');
              }
              break;
            case 'state_sync':
              if (msg.state) {
                setAllowMemberControl(msg.state.allow_member_control);
                onStateSyncRef.current(msg.state, msg.server_time_ms || Date.now(), msg.operator, msg.action);
              }
              break;
            case 'permission_update':
              if (typeof msg.allow_member_control === 'boolean') {
                setAllowMemberControl(msg.allow_member_control);
                onErrorMsgRef.current(
                  msg.allow_member_control ? '房主已开放成员进度控制权限' : '房主已禁用成员控制，当前跟随房主进度'
                );
              }
              break;
            case 'members_update':
              if (msg.members) setMembers(msg.members);
              if (msg.max_members) setMaxMembers(msg.max_members);
              break;
            case 'room_dissolved':
              stoppedRef.current = true;
              onDissolvedRef.current(msg.reason || 'host_dissolved');
              break;
            case 'error':
              if (msg.message) onErrorMsgRef.current(msg.message);
              break;
          }
        } catch {
          // ignore invalid frame
        }
      };

      ws.onclose = () => {
        setConnected(false);
        wsRef.current = null;
        if (pingTimerRef.current !== null) {
          window.clearInterval(pingTimerRef.current);
          pingTimerRef.current = null;
        }
        if (stoppedRef.current) return;
        const delay = Math.min(8000, 1000 * Math.pow(2, attemptRef.current));
        attemptRef.current += 1;
        retryTimerRef.current = window.setTimeout(connect, delay);
      };
    };

    connect();

    return () => {
      stoppedRef.current = true;
      if (retryTimerRef.current !== null) {
        window.clearTimeout(retryTimerRef.current);
        retryTimerRef.current = null;
      }
      if (pingTimerRef.current !== null) {
        window.clearInterval(pingTimerRef.current);
        pingTimerRef.current = null;
      }
      if (wsRef.current) {
        wsRef.current.close();
        wsRef.current = null;
      }
    };
  }, [roomId, enabled]);

  const sendControl = useCallback((payload: ControlPayload) => {
    const ws = wsRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    ws.send(JSON.stringify({ type: 'ctrl_state', ...payload }));
  }, []);

  const setMemberControl = useCallback((allow: boolean) => {
    const ws = wsRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    ws.send(JSON.stringify({ type: 'host_set_permission', allow_member_control: allow }));
  }, []);

  const computeExpectedPos = useCallback((st: RoomState) => {
    if (!st.playing) return st.position_sec;
    const elapsedSec = Math.max(0, (Date.now() + clockOffsetRef.current - st.updated_at_ms) / 1000);
    return st.position_sec + elapsedSec * (st.playback_rate || 1);
  }, []);

  return {
    connected,
    rttMs,
    role,
    members,
    maxMembers,
    allowMemberControl,
    sendControl,
    setMemberControl,
    computeExpectedPos,
  };
}
