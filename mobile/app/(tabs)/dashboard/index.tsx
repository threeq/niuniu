import React, { useCallback, useState } from 'react';
import { View, ScrollView, RefreshControl, StyleSheet, Pressable, Text } from 'react-native';
import Ionicons from '@expo/vector-icons/Ionicons';
import { useRouter } from 'expo-router';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { useThemeColors } from '../../../src/theme/useTheme';
import { spacing } from '../../../src/theme/tokens';
import { useApi } from '../../../src/hooks/useApi';
import { api } from '../../../src/api/client';
import { sessionApi } from '../../../src/api/sessions';
import { Project, Session } from '../../../src/api/types';
import { useNotificationStore } from '../../../src/stores/notificationStore';
import { QuickStats } from '../../../src/components/QuickStats';
import { SessionCard } from '../../../src/components/SessionCard';
import { ProjectCard } from '../../../src/components/ProjectCard';
import { SectionHeader } from '../../../src/components/SectionHeader';
import { ActiveDesktopSwitcher } from '../../../src/components/ActiveDesktopSwitcher';
import { FloatingNotificationButton } from '../../../src/components/FloatingNotificationButton';
import { PageHeader } from '../../../src/components/PageHeader';

const URGENT_STATUSES = ['attention', 'needs_review', 'waiting_human'];

export default function DashboardScreen() {
  const colors = useThemeColors();
  const router = useRouter();
  const insets = useSafeAreaInsets();
  const unreadCount = useNotificationStore((s) => s.unreadCount);

  const { data: projects, loading: loadingProjects, refetch: refetchProjects } = useApi<Project[]>(
    () => api.get<Project[]>('/projects'),
    [],
  );

  const { data: sessions, loading: loadingSessions, refetch: refetchSessions } = useApi<Session[]>(
    () => sessionApi.list(),
    [],
  );

  const loading = loadingProjects || loadingSessions;

  const onRefresh = useCallback(() => {
    refetchProjects();
    refetchSessions();
  }, [refetchProjects, refetchSessions]);

  const [runningCollapsed, setRunningCollapsed] = useState(true);

  const sortByUpdated = (a: Session, b: Session) =>
    new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime();
  const urgentSessions = (sessions ?? [])
    .filter((s) => URGENT_STATUSES.includes(s.status))
    .sort((a, b) => {
      if (a.status !== b.status) {
        const ai = URGENT_STATUSES.indexOf(a.status);
        const bi = URGENT_STATUSES.indexOf(b.status);
        return ai - bi;
      }
      return sortByUpdated(a, b);
    });
  const runningSessions = (sessions ?? [])
    .filter((s) => s.status === 'running')
    .sort(sortByUpdated);
  const totalActiveSessions = urgentSessions.length + runningSessions.length;

  const sortedProjects = [...(projects ?? [])].sort(
    (a, b) => new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime(),
  );

  return (
    <View style={[styles.screen, { backgroundColor: colors.bg.base, paddingTop: insets.top }]}>
      <PageHeader
        title="首页"
        leftIcon={{
          name: 'settings-outline',
          onPress: () => router.push('/settings'),
          accessibilityLabel: '设置',
        }}
        rightActions={<ActiveDesktopSwitcher />}
      />
      <ScrollView
        contentContainerStyle={styles.scrollContent}
        refreshControl={<RefreshControl refreshing={loading} onRefresh={onRefresh} />}
      >
        {/* Quick Stats */}
        <View style={styles.section}>
          <QuickStats
            items={[
              { value: urgentSessions.length, label: '待处理', color: colors.status.warning },
              { value: runningSessions.length, label: '运行中', color: colors.status.success },
              { value: unreadCount, label: '未读', color: colors.brand.accent },
            ]}
          />
        </View>

        {/* Sessions section — urgent (attention + needs_review + waiting_human)
            always visible at top; running listed below as a collapsible sub-group. */}
        {totalActiveSessions > 0 && (
          <View style={styles.section}>
            <SectionHeader
              title="会话"
              actionLabel="全部 →"
              onAction={() => router.push('/(tabs)/sessions')}
            />
            <View style={{ gap: spacing.sm }}>
              {urgentSessions.map((s) => (
                <SessionCard
                  key={s.id}
                  session={s}
                  onPress={() => router.push(`/session/${s.id}`)}
                />
              ))}
              {runningSessions.length > 0 && (
                <>
                  <Pressable
                    onPress={() => setRunningCollapsed((v) => !v)}
                    hitSlop={8}
                    accessibilityRole="button"
                    accessibilityLabel={runningCollapsed ? '展开运行中列表' : '折叠运行中列表'}
                    style={styles.subGroupHeader}
                  >
                    <Ionicons
                      name={runningCollapsed ? 'chevron-forward' : 'chevron-down'}
                      size={14}
                      color={colors.text.secondary}
                    />
                    <Text style={[styles.subGroupTitle, { color: colors.text.secondary }]}>
                      运行中 ({runningSessions.length})
                    </Text>
                  </Pressable>
                  {!runningCollapsed && runningSessions.map((s) => (
                    <SessionCard
                      key={s.id}
                      session={s}
                      onPress={() => router.push(`/session/${s.id}`)}
                    />
                  ))}
                </>
              )}
            </View>
          </View>
        )}

        {/* Projects */}
        <View style={styles.section}>
          <SectionHeader title="项目" actionLabel="全部 →" onAction={() => router.push('/(tabs)/projects')} />
          <View style={{ gap: spacing.sm }}>
            {sortedProjects.map((p) => (
              <ProjectCard
                key={p.id}
                project={p}
                onPress={() => router.push(`/project/${p.id}`)}
              />
            ))}
          </View>
        </View>
      </ScrollView>
      <FloatingNotificationButton />
    </View>
  );
}

const styles = StyleSheet.create({
  screen: {
    flex: 1,
  },
  scrollContent: {
    paddingBottom: spacing['2xl'],
  },
  section: {
    paddingHorizontal: spacing.lg + 4,
    marginBottom: spacing.lg,
  },
  subGroupHeader: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: spacing.xs,
    paddingVertical: spacing.xs,
    marginTop: spacing.xs,
  },
  subGroupTitle: {
    fontSize: 13,
    fontWeight: '500',
  },
});
