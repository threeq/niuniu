import { Stack, useLocalSearchParams, useRouter } from 'expo-router';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ActivityIndicator,
  Alert,
  Pressable,
  RefreshControl,
  StyleSheet,
  Text,
  TouchableOpacity,
  View,
} from 'react-native';
import Ionicons from '@expo/vector-icons/Ionicons';
import type { BottomSheetModal } from '@gorhom/bottom-sheet';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import { api } from '../../src/api/client';
import { sessionApi } from '../../src/api/sessions';
import type { Project, ProjectSessionGroup } from '../../src/api/types';
import {
  ConfirmDialog,
  CreateSessionSheet,
  EmptyState,
  GroupedSessionList,
  SkeletonCard,
} from '../../src/components';
import { useThemeColors } from '../../src/theme/useTheme';
import { typography, spacing, radius } from '../../src/theme/tokens';
import { groupProjectSessions } from '../../src/utils/groupSessions';

export default function ProjectDetailScreen() {
  const colors = useThemeColors();
  const insets = useSafeAreaInsets();
  const router = useRouter();
  const { id } = useLocalSearchParams<{ id: string }>();
  const projectId = id ? Number(id) : NaN;

  const [project, setProject] = useState<Project | null>(null);
  const [groups, setGroups] = useState<ProjectSessionGroup[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [includeArchived, setIncludeArchived] = useState(false);
  const [showMenu, setShowMenu] = useState(false);
  const [showDeleteDialog, setShowDeleteDialog] = useState(false);
  const createSheetRef = useRef<BottomSheetModal>(null);

  const fetchData = useCallback(async () => {
    if (!Number.isFinite(projectId)) {
      setError('无效的项目 ID');
      setLoading(false);
      setRefreshing(false);
      return;
    }
    setError(null);
    try {
      const [proj, res] = await Promise.all([
        api.get<Project>(`/projects/${projectId}`).catch(() => null),
        sessionApi.listProjectSessions(projectId, { includeArchived }),
      ]);
      setProject(proj);
      setGroups(res.groups ?? []);
    } catch (err: any) {
      setError(err?.message ?? '加载失败');
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, [projectId, includeArchived]);

  useEffect(() => {
    setLoading(true);
    fetchData();
  }, [fetchData]);

  const onRefresh = useCallback(() => {
    setRefreshing(true);
    fetchData();
  }, [fetchData]);

  const sections = useMemo(() => groupProjectSessions(groups), [groups]);
  const totalSessions = useMemo(
    () => groups.reduce((sum, g) => sum + g.sessions.length, 0),
    [groups],
  );

  const handleDeleteProject = useCallback(async () => {
    try {
      await api.delete(`/projects/${projectId}`);
      Alert.alert('已删除', '项目已成功删除');
      router.back();
    } catch {
      Alert.alert('删除失败', '无法删除项目，请稍后重试');
    }
  }, [projectId, router]);

  if (loading) {
    return (
      <View style={[styles.container, { backgroundColor: colors.bg.base, paddingTop: insets.top }]}>
        <Stack.Screen options={{ headerShown: false }} />
        <View style={[styles.header, { borderBottomColor: colors.border.default }]}>
          <Pressable onPress={() => router.back()} hitSlop={8} style={styles.headerIcon}>
            <Ionicons name="chevron-back" size={24} color={colors.text.primary} />
          </Pressable>
          <Text style={[styles.headerTitle, { color: colors.text.primary }]} numberOfLines={1}>
            {project?.name ?? '项目详情'}
          </Text>
          <View style={styles.headerIcon} />
        </View>
        <View style={styles.center}>
          <ActivityIndicator size="large" color={colors.brand.accent} />
        </View>
      </View>
    );
  }

  return (
    <View style={[styles.container, { backgroundColor: colors.bg.base, paddingTop: insets.top }]}>
      <Stack.Screen options={{ headerShown: false }} />

      {/* Header: back + project title + overflow menu */}
      <View style={[styles.header, { borderBottomColor: colors.border.default }]}>
        <Pressable onPress={() => router.back()} hitSlop={8} style={styles.headerIcon}>
          <Ionicons name="chevron-back" size={24} color={colors.text.primary} />
        </Pressable>
        <Text style={[styles.headerTitle, { color: colors.text.primary }]} numberOfLines={1}>
          {project?.name ?? '项目详情'}
        </Text>
        <Pressable
          onPress={() => setShowMenu((v) => !v)}
          hitSlop={8}
          style={styles.headerIcon}
          accessibilityRole="button"
          accessibilityLabel="更多操作"
        >
          <Ionicons name="ellipsis-horizontal" size={22} color={colors.text.secondary} />
        </Pressable>
      </View>

      {/* Dropdown menu */}
      {showMenu && (
        <View style={styles.dropdownOverlay}>
          <Pressable style={styles.dropdownBackdrop} onPress={() => setShowMenu(false)} />
          <View style={[styles.dropdown, { backgroundColor: colors.bg.surface, borderColor: colors.border.default }]}>
            <TouchableOpacity
              style={styles.dropdownItem}
              onPress={() => {
                setShowMenu(false);
                setShowDeleteDialog(true);
              }}
            >
              <Ionicons name="trash-outline" size={18} color={colors.status.error} />
              <Text style={[styles.dropdownText, { color: colors.status.error }]}>
                删除项目
              </Text>
            </TouchableOpacity>
          </View>
        </View>
      )}

      {/* Project summary + archive toggle */}
      <View style={styles.summary}>
        <View style={styles.summaryTop}>
          <Text style={[styles.summaryMeta, { color: colors.text.secondary }]}>
            {totalSessions} 个会话
          </Text>
          <Pressable
            onPress={() => setIncludeArchived((v) => !v)}
            style={[
              styles.archiveToggle,
              {
                backgroundColor: includeArchived ? colors.brand.accent : colors.bg.muted,
                borderColor: includeArchived ? colors.brand.accent : colors.border.default,
              },
            ]}
            accessibilityRole="button"
          >
            <Ionicons
              name="archive-outline"
              size={13}
              color={includeArchived ? '#fff' : colors.text.secondary}
            />
            <Text
              style={[
                styles.archiveToggleText,
                { color: includeArchived ? '#fff' : colors.text.secondary },
              ]}
            >
              显示归档
            </Text>
          </Pressable>
        </View>
        {project?.description ? (
          <Text style={[styles.summaryDesc, { color: colors.text.secondary }]}>
            {project.description}
          </Text>
        ) : null}
      </View>

      {error ? (
        <EmptyState
          title="加载失败"
          description={error}
          actionLabel="重试"
          onAction={fetchData}
        />
      ) : (
        <GroupedSessionList
          sections={sections}
          isSearchActive={false}
          onSessionPress={(s) => router.push(`/session/${s.id}`)}
          refreshControl={
            <RefreshControl
              refreshing={refreshing}
              onRefresh={onRefresh}
              tintColor={colors.brand.accent}
            />
          }
          ListHeaderComponent={
            loading && totalSessions === 0 ? (
              <View style={styles.skeletonList}>
                <SkeletonCard />
                <SkeletonCard />
              </View>
            ) : null
          }
          ListEmptyComponent={
            <EmptyState
              title="暂无会话"
              description="创建会话来开始工作"
              actionLabel="创建会话"
              onAction={() => createSheetRef.current?.present()}
            />
          }
        />
      )}

      {/* FAB for new session */}
      <TouchableOpacity
        style={[styles.fab, { backgroundColor: colors.brand.accent }]}
        onPress={() => createSheetRef.current?.present()}
        accessibilityRole="button"
        accessibilityLabel="创建会话"
      >
        <Ionicons name="add" size={28} color="#fff" />
      </TouchableOpacity>

      <ConfirmDialog
        visible={showDeleteDialog}
        title="删除项目"
        message="确定要删除此项目吗？此操作不可撤销，项目下的普通会话将一并删除。"
        confirmLabel="删除"
        onConfirm={handleDeleteProject}
        onCancel={() => setShowDeleteDialog(false)}
        destructive
      />

      <CreateSessionSheet
        ref={createSheetRef}
        projectId={Number.isFinite(projectId) ? projectId : undefined}
        onCreated={(created) => {
          if (created?.id) router.push(`/session/${created.id}`);
          fetchData();
        }}
      />
    </View>
  );
}

const styles = StyleSheet.create({
  container: { flex: 1 },
  center: { flex: 1, justifyContent: 'center', alignItems: 'center' },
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
  summary: {
    paddingHorizontal: spacing.lg,
    paddingTop: spacing.sm,
    paddingBottom: spacing.xs,
  },
  summaryTop: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
  },
  summaryMeta: {
    ...typography.caption,
  },
  summaryDesc: {
    ...typography.caption,
    marginTop: spacing.xs,
  },
  archiveToggle: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    paddingHorizontal: spacing.sm,
    paddingVertical: 4,
    borderRadius: radius.full,
    borderWidth: 1,
  },
  archiveToggleText: {
    fontSize: 11,
    fontWeight: '500',
  },
  dropdownOverlay: {
    position: 'absolute',
    top: 56,
    right: spacing.md,
    zIndex: 100,
  },
  dropdownBackdrop: {
    position: 'absolute',
    top: -20,
    left: -40,
    right: -20,
    bottom: -100,
  },
  dropdown: {
    borderRadius: radius.md,
    borderWidth: 1,
    shadowColor: '#000',
    shadowOffset: { width: 0, height: 4 },
    shadowOpacity: 0.15,
    shadowRadius: 12,
    elevation: 8,
    minWidth: 160,
    overflow: 'hidden',
  },
  dropdownItem: {
    flexDirection: 'row',
    alignItems: 'center',
    paddingHorizontal: spacing.lg,
    paddingVertical: spacing.md,
    gap: spacing.md,
  },
  dropdownText: {
    ...typography.body,
  },
  skeletonList: {
    paddingHorizontal: spacing.lg,
    gap: spacing.md,
    paddingTop: spacing.md,
  },
  fab: {
    position: 'absolute',
    bottom: spacing.xl,
    right: spacing.xl,
    width: 56,
    height: 56,
    borderRadius: 28,
    justifyContent: 'center',
    alignItems: 'center',
    shadowColor: '#000',
    shadowOffset: { width: 0, height: 4 },
    shadowOpacity: 0.3,
    shadowRadius: 8,
    elevation: 6,
  },
});
