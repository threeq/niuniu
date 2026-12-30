import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
  ActivityIndicator,
  Pressable,
  RefreshControl,
  ScrollView,
  StyleSheet,
  Text,
  TouchableOpacity,
  View,
} from 'react-native';
import { Stack, useLocalSearchParams, useRouter } from 'expo-router';
import Ionicons from '@expo/vector-icons/Ionicons';
import type { BottomSheetModal } from '@gorhom/bottom-sheet';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { sessionApi } from '../../src/api/sessions';
import type { Bot, BotGroup, Session } from '../../src/api/types';
import {
  Card,
  CreateSessionSheet,
  EmptyState,
  SessionCard,
  StatusBadge,
} from '../../src/components';
import { useThemeColors } from '../../src/theme/useTheme';
import { spacing, radius, typography } from '../../src/theme/tokens';
import { mapSessionStatus } from '../../src/utils/sessionCardHelpers';

export default function BotDetailScreen() {
  const { id } = useLocalSearchParams<{ id: string }>();
  const colors = useThemeColors();
  const router = useRouter();
  const insets = useSafeAreaInsets();
  const createSheetRef = useRef<BottomSheetModal>(null);

  const [bot, setBot] = useState<Bot | null>(null);
  const [mainSession, setMainSession] = useState<Session | null>(null);
  const [sessions, setSessions] = useState<Session[]>([]);
  const [groups, setGroups] = useState<BotGroup[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const fetchData = useCallback(async () => {
    if (!id) return;
    setError(null);
    try {
      const [botRes, mainRes, sessionList, groupList] = await Promise.all([
        sessionApi.getBot(id),
        sessionApi.getBotMain(id).catch(() => null),
        sessionApi.listBotSessions(id).catch(() => [] as Session[]),
        sessionApi.listBotGroups(id).catch(() => [] as BotGroup[]),
      ]);
      setBot(botRes);
      setMainSession(mainRes?.session ?? null);
      setSessions(sessionList);
      setGroups(groupList);
    } catch (err: any) {
      setError(err?.message ?? '加载失败');
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, [id]);

  useEffect(() => {
    fetchData();
  }, [fetchData]);

  const onRefresh = useCallback(() => {
    setRefreshing(true);
    fetchData();
  }, [fetchData]);

  if (loading) {
    return (
      <View style={[styles.container, { backgroundColor: colors.bg.base, paddingTop: insets.top }]}>
        <Stack.Screen options={{ headerShown: false }} />
        <View style={styles.header}>
          <Pressable onPress={() => router.back()} hitSlop={8} style={styles.headerIcon}>
            <Ionicons name="chevron-back" size={24} color={colors.text.primary} />
          </Pressable>
          <Text style={[styles.headerTitle, { color: colors.text.primary }]}>Bot</Text>
          <View style={styles.headerIcon} />
        </View>
        <View style={styles.center}>
          <ActivityIndicator size="large" color={colors.brand.accent} />
        </View>
      </View>
    );
  }

  if (error || !bot) {
    return (
      <View style={[styles.container, { backgroundColor: colors.bg.base, paddingTop: insets.top }]}>
        <Stack.Screen options={{ headerShown: false }} />
        <View style={styles.header}>
          <Pressable onPress={() => router.back()} hitSlop={8} style={styles.headerIcon}>
            <Ionicons name="chevron-back" size={24} color={colors.text.primary} />
          </Pressable>
          <Text style={[styles.headerTitle, { color: colors.text.primary }]}>Bot</Text>
          <View style={styles.headerIcon} />
        </View>
        <EmptyState
          title="加载失败"
          description={error ?? '未找到 Bot'}
          actionLabel="重试"
          onAction={fetchData}
        />
      </View>
    );
  }

  return (
    <View style={[styles.container, { backgroundColor: colors.bg.base, paddingTop: insets.top }]}>
      <Stack.Screen options={{ headerShown: false }} />

      <View style={[styles.header, { borderBottomColor: colors.border.default }]}>
        <Pressable onPress={() => router.back()} hitSlop={8} style={styles.headerIcon}>
          <Ionicons name="chevron-back" size={24} color={colors.text.primary} />
        </Pressable>
        <Text style={[styles.headerTitle, { color: colors.text.primary }]} numberOfLines={1}>
          {bot.name}
        </Text>
        <Pressable onPress={fetchData} hitSlop={8} style={styles.headerIcon}>
          <Ionicons name="refresh-outline" size={22} color={colors.text.secondary} />
        </Pressable>
      </View>

      <ScrollView
        contentContainerStyle={styles.scroll}
        refreshControl={
          <RefreshControl refreshing={refreshing} onRefresh={onRefresh} tintColor={colors.brand.accent} />
        }
      >
        {/* Bot summary */}
        <Card>
          <View style={styles.botHeader}>
            <View style={[styles.avatar, { backgroundColor: colors.brand.accentLight }]}>
              <Text style={[styles.avatarText, { color: colors.brand.accent }]}>
                {(bot.name || 'B').slice(0, 1).toUpperCase()}
              </Text>
            </View>
            <View style={{ flex: 1 }}>
              <Text style={[styles.botName, { color: colors.text.primary }]}>{bot.name}</Text>
              {bot.description ? (
                <Text style={[styles.botDesc, { color: colors.text.secondary }]}>{bot.description}</Text>
              ) : null}
              <Text style={[styles.botMeta, { color: colors.text.tertiary }]}>
                状态：{bot.status}
              </Text>
            </View>
          </View>
        </Card>

        {/* Main conversation */}
        <Text style={[styles.sectionTitle, { color: colors.text.secondary }]}>主对话</Text>
        {mainSession ? (
          <Pressable onPress={() => router.push(`/session/${mainSession.id}`)}>
            <Card>
              <View style={styles.mainRow}>
                <Ionicons name="chatbubble-ellipses-outline" size={20} color={colors.brand.accent} />
                <View style={{ flex: 1 }}>
                  <Text style={[styles.mainTitle, { color: colors.text.primary }]} numberOfLines={1}>
                    {mainSession.title || mainSession.name || '主对话'}
                  </Text>
                  <Text style={[styles.botMeta, { color: colors.text.tertiary }]}>
                    session #{mainSession.id}
                  </Text>
                </View>
                <StatusBadge status={mapSessionStatus(mainSession)} />
                <Ionicons name="chevron-forward" size={18} color={colors.text.tertiary} />
              </View>
            </Card>
          </Pressable>
        ) : (
          <Text style={[styles.emptyHint, { color: colors.text.tertiary }]}>暂无主对话</Text>
        )}

        {/* Sessions (excludes main) */}
        <View style={styles.sectionHeaderRow}>
          <Text style={[styles.sectionTitle, { color: colors.text.secondary }]}>
            会话 ({sessions.length})
          </Text>
        </View>
        {sessions.length === 0 ? (
          <Text style={[styles.emptyHint, { color: colors.text.tertiary }]}>
            暂无 Bot 会话，点击右下角 + 创建
          </Text>
        ) : (
          <View style={styles.sessionList}>
            {sessions.map((s) => (
              <SessionCard
                key={s.id}
                session={s}
                onPress={() => router.push(`/session/${s.id}`)}
              />
            ))}
          </View>
        )}

        {/* Discussion groups */}
        <Text style={[styles.sectionTitle, { color: colors.text.secondary }]}>
          讨论组 ({groups.length})
        </Text>
        {groups.length === 0 ? (
          <Text style={[styles.emptyHint, { color: colors.text.tertiary }]}>暂无讨论组</Text>
        ) : (
          <View style={styles.sessionList}>
            {groups.map((g) => (
              <Pressable key={g.id} onPress={() => router.push(`/bot-group/${g.id}`)}>
                <Card>
                  <View style={styles.groupRow}>
                    <Ionicons name="people-outline" size={20} color={colors.brand.accent} />
                    <View style={{ flex: 1 }}>
                      <Text style={[styles.mainTitle, { color: colors.text.primary }]} numberOfLines={1}>
                        {g.name}
                      </Text>
                      <Text style={[styles.botMeta, { color: colors.text.tertiary }]}>
                        {g.member_count} 位成员{g.description ? ` · ${g.description}` : ''}
                      </Text>
                    </View>
                    <Ionicons name="chevron-forward" size={18} color={colors.text.tertiary} />
                  </View>
                </Card>
              </Pressable>
            ))}
          </View>
        )}
      </ScrollView>

      <TouchableOpacity
        style={[styles.fab, { backgroundColor: colors.brand.accent }]}
        onPress={() => createSheetRef.current?.present()}
        accessibilityRole="button"
        accessibilityLabel="创建 Bot 会话"
      >
        <Ionicons name="add" size={28} color="#fff" />
      </TouchableOpacity>

      <CreateSessionSheet
        ref={createSheetRef}
        botId={Number(id)}
        onCreated={(created) => {
          fetchData();
          if (created?.id) router.push(`/session/${created.id}`);
        }}
      />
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
  headerTitle: {
    ...typography.sectionHead,
    flex: 1,
  },
  scroll: {
    padding: spacing.lg,
    paddingBottom: spacing['3xl'],
    gap: spacing.sm,
  },
  botHeader: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: spacing.md,
  },
  avatar: {
    width: 48,
    height: 48,
    borderRadius: 24,
    alignItems: 'center',
    justifyContent: 'center',
  },
  avatarText: { fontSize: 20, fontWeight: '700' },
  botName: { fontSize: 17, fontWeight: '600' },
  botDesc: { fontSize: 13, marginTop: 2 },
  botMeta: { fontSize: 12, marginTop: 2 },
  sectionTitle: {
    ...typography.label,
    marginTop: spacing.md,
    marginBottom: spacing.xs,
  },
  sectionHeaderRow: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
  },
  mainRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: spacing.md,
  },
  mainTitle: {
    fontSize: 15,
    fontWeight: '600',
  },
  groupRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: spacing.md,
  },
  sessionList: {
    gap: spacing.sm,
  },
  emptyHint: {
    ...typography.caption,
    paddingVertical: spacing.sm,
  },
  fab: {
    position: 'absolute',
    bottom: spacing.xl,
    right: spacing.xl,
    width: 56,
    height: 56,
    borderRadius: radius.full,
    alignItems: 'center',
    justifyContent: 'center',
    shadowColor: '#000',
    shadowOffset: { width: 0, height: 4 },
    shadowOpacity: 0.3,
    shadowRadius: 8,
    elevation: 6,
  },
});
