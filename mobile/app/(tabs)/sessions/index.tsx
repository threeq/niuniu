import { router } from 'expo-router';
import React, { useMemo, useRef, useState } from 'react';
import {
  Pressable,
  RefreshControl,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import Ionicons from '@expo/vector-icons/Ionicons';
import type { BottomSheetModal } from '@gorhom/bottom-sheet';
import { api } from '../../../src/api/client';
import { sessionApi, SESSION_STATUSES } from '../../../src/api/sessions';
import type { Bot, Session, SessionStatus } from '../../../src/api/types';
import {
  Card,
  CreateSessionSheet,
  EmptyState,
  FilterChips,
  GroupedSessionList,
  SkeletonCard,
  StatusBadge,
} from '../../../src/components';
import { FloatingNotificationButton } from '../../../src/components/FloatingNotificationButton';
import { PageHeader } from '../../../src/components/PageHeader';
import { SearchBar } from '../../../src/components/SearchBar';
import { useApi } from '../../../src/hooks/useApi';
import { useThemeColors } from '../../../src/theme/useTheme';
import { spacing, radius, typography } from '../../../src/theme/tokens';
import { mapSessionStatus } from '../../../src/utils/sessionCardHelpers';
import { groupSessions } from '../../../src/utils/groupSessions';

const STATUS_FILTERS = [
  { label: '全部', value: 'all' },
  { label: '运行中', value: 'running' },
  { label: '待审核', value: 'needs_review' },
  { label: '等待输入', value: 'waiting_human' },
  { label: '需关注', value: 'attention' },
  { label: '已完成', value: 'done' },
  { label: '失败', value: 'failed' },
];

type TabMode = 'sessions' | 'bots';

export default function SessionsScreen() {
  const colors = useThemeColors();
  const insets = useSafeAreaInsets();
  const [mode, setMode] = useState<TabMode>('sessions');
  const [search, setSearch] = useState('');
  const [showSearch, setShowSearch] = useState(false);
  const [statusFilter, setStatusFilter] = useState('all');
  const createSheetRef = useRef<BottomSheetModal>(null);

  const { data: sessions, loading, error, refetch } = useApi<Session[]>(
    () => sessionApi.list(),
    [],
  );

  const {
    data: bots,
    loading: botsLoading,
    error: botsError,
    refetch: refetchBots,
  } = useApi<Bot[]>(
    () => api.get<Bot[]>('/bots').then((res) => res ?? []),
    [],
  );

  const filtered = useMemo(() => {
    let list = sessions ?? [];
    if (statusFilter !== 'all') {
      list = list.filter((s) => mapSessionStatus(s) === statusFilter);
    }
    if (search.trim()) {
      const q = search.trim().toLowerCase();
      list = list.filter(
        (s) =>
          (s.title ?? '').toLowerCase().includes(q) ||
          (s.name ?? '').toLowerCase().includes(q) ||
          (s.project_name ?? '').toLowerCase().includes(q) ||
          (s.bot_name ?? '').toLowerCase().includes(q),
      );
    }
    return list;
  }, [sessions, statusFilter, search]);

  const sections = useMemo(
    () => groupSessions(filtered, { statsSource: sessions ?? [] }),
    [filtered, sessions],
  );
  const isSearchActive = search.trim() !== '';
  const isInitialLoading = loading && !sessions;

  const filteredBots = useMemo(() => {
    let list = bots ?? [];
    if (search.trim()) {
      const q = search.trim().toLowerCase();
      list = list.filter(
        (b) =>
          b.name.toLowerCase().includes(q) ||
          (b.description ?? '').toLowerCase().includes(q),
      );
    }
    return list;
  }, [bots, search]);

  const header = (
    <PageHeader
      title="会话"
      leftIcon={{ name: 'settings-outline', onPress: () => router.push('/settings'), accessibilityLabel: '设置' }}
      rightActions={
        <Pressable
          onPress={() => {
            if (showSearch) setSearch('');
            setShowSearch((v) => !v);
          }}
          hitSlop={8}
          accessibilityRole="button"
          accessibilityLabel={showSearch ? '关闭搜索' : '搜索'}
        >
          <Ionicons
            name={showSearch ? 'close-outline' : 'search-outline'}
            size={22}
            color={colors.text.secondary}
          />
        </Pressable>
      }
    />
  );

  const modeBar = (
    <View style={styles.modeBar}>
      {([
        { key: 'sessions', label: '会话', icon: 'chatbubbles-outline' },
        { key: 'bots', label: 'Bots', icon: 'hardware-chip-outline' },
      ] as const).map((opt) => {
        const active = mode === opt.key;
        return (
          <Pressable
            key={opt.key}
            onPress={() => setMode(opt.key)}
            style={[
              styles.modeBtn,
              {
                backgroundColor: active ? colors.brand.accent : colors.bg.muted,
                borderColor: active ? colors.brand.accent : colors.border.default,
              },
            ]}
            accessibilityRole="button"
          >
            <Ionicons name={opt.icon} size={14} color={active ? '#fff' : colors.text.secondary} />
            <Text style={[styles.modeText, { color: active ? '#fff' : colors.text.secondary }]}>
              {opt.label}
            </Text>
          </Pressable>
        );
      })}
    </View>
  );

  let body: React.ReactNode;
  if (mode === 'sessions') {
    if (error && !sessions) {
      body = (
        <EmptyState
          title="加载失败"
          description={error}
          actionLabel="重试"
          onAction={refetch}
        />
      );
    } else if (isInitialLoading) {
      body = (
        <View style={styles.skeletonList}>
          <SkeletonCard />
          <SkeletonCard />
          <SkeletonCard />
        </View>
      );
    } else {
      body = (
        <GroupedSessionList
          sections={sections}
          isSearchActive={isSearchActive}
          onSessionPress={(s) => router.push(`/session/${s.id}`)}
          refreshControl={
            <RefreshControl
              refreshing={loading && !!sessions}
              onRefresh={refetch}
              tintColor={colors.brand.accent}
            />
          }
          ListHeaderComponent={
            <View style={styles.filterWrap}>
              <FilterChips
                options={STATUS_FILTERS}
                selected={statusFilter}
                onSelect={setStatusFilter}
              />
            </View>
          }
          ListEmptyComponent={
            <EmptyState
              title="暂无会话"
              description={
                search || statusFilter !== 'all'
                  ? '没有符合条件的会话'
                  : '创建会话来开始工作'
              }
            />
          }
        />
      );
    }
  } else {
    if (botsError && !bots) {
      body = (
        <EmptyState
          title="加载失败"
          description={botsError}
          actionLabel="重试"
          onAction={refetchBots}
        />
      );
    } else if (botsLoading && !bots) {
      body = (
        <View style={styles.skeletonList}>
          <SkeletonCard />
          <SkeletonCard />
        </View>
      );
    } else {
      body = (
        <ScrollView
          contentContainerStyle={styles.botList}
          refreshControl={
            <RefreshControl
              refreshing={botsLoading && !!bots}
              onRefresh={refetchBots}
              tintColor={colors.brand.accent}
            />
          }
        >
          {filteredBots.length === 0 ? (
            <EmptyState
              title="暂无 Bot"
              description={search ? '没有符合条件的 Bot' : '在桌面端创建 Bot 后会显示在这里'}
            />
          ) : (
            filteredBots.map((bot) => (
              <Pressable key={bot.id} onPress={() => router.push(`/bot/${bot.id}`)}>
                <Card>
                  <View style={styles.botRow}>
                    <View
                      style={[
                        styles.botAvatar,
                        { backgroundColor: colors.brand.accentLight },
                      ]}
                    >
                      <Text style={[styles.botAvatarText, { color: colors.brand.accent }]}>
                        {(bot.name || 'B').slice(0, 1).toUpperCase()}
                      </Text>
                    </View>
                    <View style={styles.botInfo}>
                      <Text style={[styles.botName, { color: colors.text.primary }]} numberOfLines={1}>
                        {bot.name}
                      </Text>
                      {bot.description ? (
                        <Text
                          style={[styles.botDesc, { color: colors.text.secondary }]}
                          numberOfLines={1}
                        >
                          {bot.description}
                        </Text>
                      ) : null}
                      <View style={styles.botMetaRow}>
                        <StatusBadge
                          status={
                            bot.status === 'paused' ? 'queued'
                              : bot.status === 'error' ? 'failed'
                                : (bot.status as SessionStatus) || 'idle'
                          }
                        />
                        <Text style={[styles.botMeta, { color: colors.text.tertiary }]}>
                          {bot.status}
                        </Text>
                      </View>
                    </View>
                    <Ionicons name="chevron-forward" size={18} color={colors.text.tertiary} />
                  </View>
                </Card>
              </Pressable>
            ))
          )}
        </ScrollView>
      );
    }
  }

  return (
    <View style={[styles.container, { backgroundColor: colors.bg.base, paddingTop: insets.top }]}>
      {header}
      {modeBar}

      <SearchBar
        visible={showSearch}
        value={search}
        onChange={setSearch}
        placeholder={mode === 'sessions' ? '搜索会话...' : '搜索 Bot...'}
      />

      {body}

      <Pressable
        onPress={() => createSheetRef.current?.present()}
        accessibilityRole="button"
        accessibilityLabel="创建会话"
        style={[styles.fab, { backgroundColor: colors.brand.accent }]}
      >
        <Ionicons name="add" size={28} color="#fff" />
      </Pressable>

      <CreateSessionSheet
        ref={createSheetRef}
        onCreated={(created) => {
          refetch();
          if (created?.id) router.push(`/session/${created.id}`);
        }}
      />

      <FloatingNotificationButton />
    </View>
  );
}

const styles = StyleSheet.create({
  container: {
    flex: 1,
  },
  modeBar: {
    flexDirection: 'row',
    gap: spacing.sm,
    paddingHorizontal: spacing.lg,
    paddingBottom: spacing.sm,
  },
  modeBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: spacing.md,
    paddingVertical: 6,
    borderRadius: radius.full,
    borderWidth: 1,
  },
  modeText: {
    ...typography.caption,
    fontWeight: '600',
  },
  filterWrap: {
    marginBottom: spacing.md,
  },
  skeletonList: {
    paddingHorizontal: spacing.lg,
    gap: spacing.md,
  },
  botList: {
    paddingHorizontal: spacing.lg,
    paddingBottom: spacing['3xl'],
    gap: spacing.sm,
  },
  botRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: spacing.md,
  },
  botAvatar: {
    width: 42,
    height: 42,
    borderRadius: 21,
    alignItems: 'center',
    justifyContent: 'center',
  },
  botAvatarText: {
    fontSize: 18,
    fontWeight: '700',
  },
  botInfo: {
    flex: 1,
    gap: 2,
  },
  botName: {
    fontSize: 16,
    fontWeight: '600',
  },
  botDesc: {
    fontSize: 13,
  },
  botMetaRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: spacing.sm,
    marginTop: 2,
  },
  botMeta: {
    fontSize: 12,
  },
  fab: {
    position: 'absolute',
    right: spacing.lg,
    bottom: spacing.lg,
    width: 56,
    height: 56,
    borderRadius: radius.full,
    alignItems: 'center',
    justifyContent: 'center',
    shadowColor: '#000',
    shadowOpacity: 0.18,
    shadowRadius: 8,
    shadowOffset: { width: 0, height: 3 },
    elevation: 6,
  },
});
