import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
  ActivityIndicator,
  Alert,
  FlatList,
  KeyboardAvoidingView,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import { Stack, useLocalSearchParams, useRouter } from 'expo-router';
import Ionicons from '@expo/vector-icons/Ionicons';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { sessionApi } from '../../src/api/sessions';
import type { BotGroup, BotGroupMember, BotGroupMessage } from '../../src/api/types';
import { useThemeColors } from '../../src/theme/useTheme';
import { spacing, radius, typography } from '../../src/theme/tokens';

const POLL_MS = 5000;

function formatTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const hh = String(d.getHours()).padStart(2, '0');
  const mm = String(d.getMinutes()).padStart(2, '0');
  return `${hh}:${mm}`;
}

export default function BotGroupScreen() {
  const { id } = useLocalSearchParams<{ id: string }>();
  const colors = useThemeColors();
  const router = useRouter();
  const insets = useSafeAreaInsets();

  const [group, setGroup] = useState<BotGroup | null>(null);
  const [members, setMembers] = useState<BotGroupMember[]>([]);
  const [messages, setMessages] = useState<BotGroupMessage[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [input, setInput] = useState('');
  const [sending, setSending] = useState(false);
  const [targetBotId, setTargetBotId] = useState<number | null>(null);
  const inFlightRef = useRef(false);

  const loadMessages = useCallback(async () => {
    if (!id || inFlightRef.current) return;
    inFlightRef.current = true;
    try {
      const list = await sessionApi.listBotGroupMessages(id);
      setMessages(list);
    } catch {
      /* next poll retries */
    } finally {
      inFlightRef.current = false;
    }
  }, [id]);

  const loadAll = useCallback(async () => {
    if (!id) return;
    setError(null);
    try {
      const [g, mem] = await Promise.all([
        sessionApi.getBotGroup(id),
        sessionApi.listBotGroupMembers(id).catch(() => [] as BotGroupMember[]),
      ]);
      setGroup(g);
      setMembers(mem);
      await loadMessages();
    } catch (err: any) {
      setError(err?.message ?? '加载失败');
    } finally {
      setLoading(false);
    }
  }, [id, loadMessages]);

  useEffect(() => {
    loadAll();
  }, [loadAll]);

  useEffect(() => {
    if (!id) return;
    const timer = setInterval(loadMessages, POLL_MS);
    return () => clearInterval(timer);
  }, [id, loadMessages]);

  const handleSend = async () => {
    const trimmed = input.trim();
    if (!id || !trimmed || sending) return;
    setSending(true);
    try {
      await sessionApi.sendBotGroupMessage(id, {
        content: trimmed,
        ...(targetBotId != null ? { to_bot_id: targetBotId } : {}),
      });
      setInput('');
      await loadMessages();
    } catch (err: any) {
      Alert.alert('发送失败', err?.message ?? '无法发送消息');
    } finally {
      setSending(false);
    }
  };

  if (loading) {
    return (
      <View style={[styles.container, { backgroundColor: colors.bg.base, paddingTop: insets.top }]}>
        <Stack.Screen options={{ headerShown: false }} />
        <View style={styles.center}>
          <ActivityIndicator size="large" color={colors.brand.accent} />
        </View>
      </View>
    );
  }

  if (error || !group) {
    return (
      <View style={[styles.container, { backgroundColor: colors.bg.base, paddingTop: insets.top }]}>
        <Stack.Screen options={{ headerShown: false }} />
        <View style={styles.header}>
          <Pressable onPress={() => router.back()} hitSlop={8} style={styles.headerIcon}>
            <Ionicons name="chevron-back" size={24} color={colors.text.primary} />
          </Pressable>
          <Text style={[styles.headerTitle, { color: colors.text.primary }]}>讨论组</Text>
          <View style={styles.headerIcon} />
        </View>
        <View style={styles.center}>
          <Text style={{ color: colors.text.secondary }}>{error ?? '未找到讨论组'}</Text>
        </View>
      </View>
    );
  }

  const reversed = [...messages].reverse();

  return (
    <View style={[styles.container, { backgroundColor: colors.bg.base, paddingTop: insets.top }]}>
      <Stack.Screen options={{ headerShown: false }} />

      <View style={[styles.header, { borderBottomColor: colors.border.default }]}>
        <Pressable onPress={() => router.back()} hitSlop={8} style={styles.headerIcon}>
          <Ionicons name="chevron-back" size={24} color={colors.text.primary} />
        </Pressable>
        <View style={{ flex: 1 }}>
          <Text style={[styles.headerTitle, { color: colors.text.primary }]} numberOfLines={1}>
            {group.name}
          </Text>
          <Text style={[styles.headerSub, { color: colors.text.tertiary }]}>
            {members.length} 位成员
          </Text>
        </View>
        <Pressable onPress={loadMessages} hitSlop={8} style={styles.headerIcon}>
          <Ionicons name="refresh-outline" size={22} color={colors.text.secondary} />
        </Pressable>
      </View>

      <KeyboardAvoidingView
        style={styles.chat}
        behavior={Platform.OS === 'ios' ? 'padding' : 'height'}
      >
        <FlatList
          data={reversed}
          inverted
          keyExtractor={(m) => String(m.id)}
          contentContainerStyle={styles.listContent}
          renderItem={({ item }) => {
            const isUser = item.sender_type === 'user';
            const senderName = isUser
              ? '我'
              : item.sender_bot_name || item.sender_type || 'Bot';
            return (
              <View
                style={[
                  styles.bubble,
                  isUser
                    ? { alignSelf: 'flex-end', backgroundColor: colors.brand.accentLight }
                    : { alignSelf: 'flex-start', backgroundColor: colors.bg.surface, borderColor: colors.border.default, borderWidth: 1 },
                ]}
              >
                <View style={styles.bubbleHeader}>
                  <Text style={[styles.sender, { color: isUser ? colors.brand.accent : colors.status.success }]}>
                    {senderName}
                  </Text>
                  {item.to_bot_name ? (
                    <Text style={[styles.toText, { color: colors.text.tertiary }]}>
                      → {item.to_bot_name}
                    </Text>
                  ) : null}
                  <Text style={[styles.time, { color: colors.text.tertiary }]}>
                    {formatTime(item.created_at)}
                  </Text>
                </View>
                <Text style={[typography.body, { color: colors.text.primary }]}>
                  {item.content}
                </Text>
              </View>
            );
          }}
          ListEmptyComponent={
            <View style={styles.empty}>
              <Ionicons name="people-outline" size={36} color={colors.text.tertiary} />
              <Text style={[typography.body, { color: colors.text.tertiary }]}>
                暂无消息
              </Text>
            </View>
          }
        />

        {/* Target picker */}
        <ScrollView
          horizontal
          showsHorizontalScrollIndicator={false}
          contentContainerStyle={[styles.targetRow, { borderTopColor: colors.border.default }]}
        >
          <Pressable
            onPress={() => setTargetBotId(null)}
            style={[
              styles.targetChip,
              {
                backgroundColor: targetBotId == null ? colors.brand.accent : colors.bg.muted,
                borderColor: targetBotId == null ? colors.brand.accent : colors.border.default,
              },
            ]}
          >
            <Text style={[styles.targetChipText, { color: targetBotId == null ? '#fff' : colors.text.secondary }]}>
              仅记录
            </Text>
          </Pressable>
          {members
            .filter((m) => m.enabled)
            .map((m) => {
              const active = targetBotId === m.bot_id;
              return (
                <Pressable
                  key={m.id}
                  onPress={() => setTargetBotId(m.bot_id)}
                  style={[
                    styles.targetChip,
                    {
                      backgroundColor: active ? colors.brand.accent : colors.bg.muted,
                      borderColor: active ? colors.brand.accent : colors.border.default,
                    },
                  ]}
                >
                  <Text
                    style={[styles.targetChipText, { color: active ? '#fff' : colors.text.secondary }]}
                    numberOfLines={1}
                  >
                    @{m.bot_name}
                  </Text>
                </Pressable>
              );
            })}
        </ScrollView>

        {/* Input bar */}
        <View
          style={[
            styles.inputBar,
            {
              borderTopColor: colors.border.default,
              paddingBottom: Math.max(insets.bottom, spacing.sm),
            },
          ]}
        >
          <TextInput
            style={[
              styles.input,
              {
                backgroundColor: colors.bg.muted,
                color: colors.text.primary,
                borderColor: colors.border.default,
              },
            ]}
            value={input}
            onChangeText={setInput}
            placeholder="向讨论组发送消息…"
            placeholderTextColor={colors.text.tertiary}
            multiline
            maxLength={4000}
          />
          <Pressable
            onPress={handleSend}
            disabled={!input.trim() || sending}
            style={[
              styles.sendBtn,
              { backgroundColor: input.trim() ? colors.brand.accent : colors.bg.muted },
            ]}
          >
            {sending ? (
              <ActivityIndicator size="small" color="#fff" />
            ) : (
              <Ionicons
                name="arrow-up"
                size={18}
                color={input.trim() ? '#fff' : colors.text.tertiary}
              />
            )}
          </Pressable>
        </View>
      </KeyboardAvoidingView>
    </View>
  );
}

const styles = StyleSheet.create({
  container: { flex: 1 },
  center: { flex: 1, alignItems: 'center', justifyContent: 'center' },
  header: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: spacing.sm,
    paddingHorizontal: spacing.md,
    paddingVertical: spacing.sm,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  headerIcon: {
    width: 36,
    height: 36,
    alignItems: 'center',
    justifyContent: 'center',
  },
  headerTitle: { ...typography.sectionHead },
  headerSub: { ...typography.caption },
  chat: { flex: 1 },
  listContent: { padding: spacing.lg, gap: spacing.sm, flexGrow: 1 },
  bubble: {
    paddingHorizontal: spacing.md,
    paddingVertical: spacing.sm,
    borderRadius: radius.md,
    maxWidth: '85%',
    gap: 4,
  },
  bubbleHeader: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: spacing.xs,
  },
  sender: { ...typography.label, fontWeight: '600' },
  toText: { ...typography.caption },
  time: { ...typography.caption, marginLeft: 'auto' },
  empty: {
    flex: 1,
    alignItems: 'center',
    justifyContent: 'center',
    gap: spacing.md,
  },
  targetRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: spacing.sm,
    paddingHorizontal: spacing.md,
    paddingTop: spacing.sm,
    borderTopWidth: StyleSheet.hairlineWidth,
  },
  targetChip: {
    paddingHorizontal: spacing.md,
    paddingVertical: 4,
    borderRadius: radius.full,
    borderWidth: 1,
    maxWidth: 140,
  },
  targetChipText: { fontSize: 12, fontWeight: '500' },
  inputBar: {
    flexDirection: 'row',
    alignItems: 'flex-end',
    gap: spacing.sm,
    paddingHorizontal: spacing.md,
    paddingTop: spacing.sm,
  },
  input: {
    flex: 1,
    borderWidth: 1,
    borderRadius: radius.lg,
    paddingHorizontal: spacing.md,
    paddingVertical: spacing.sm,
    maxHeight: 120,
    minHeight: 40,
    ...typography.body,
  },
  sendBtn: {
    width: 36,
    height: 36,
    borderRadius: 18,
    alignItems: 'center',
    justifyContent: 'center',
  },
});
