import React from 'react';
import { View, Text, StyleSheet } from 'react-native';
import { useThemeColors } from '../theme/useTheme';
import { spacing, radius } from '../theme/tokens';
import type { BadgeStatus } from '../utils/sessionCardHelpers';

interface StatusBadgeProps {
  status: BadgeStatus;
  label?: string;
}

export function StatusBadge({ status, label }: StatusBadgeProps) {
  const colors = useThemeColors();

  const colorMap = {
    queued:         { text: colors.priority.p4,    bg: colors.priority.p4Bg,    defaultLabel: '排队中' },
    running:        { text: colors.status.success, bg: colors.status.successBg, defaultLabel: '运行中' },
    needs_review:   { text: colors.status.warning, bg: colors.status.warningBg, defaultLabel: '待审核' },
    waiting_human:  { text: colors.status.warning, bg: colors.status.warningBg, defaultLabel: '等待输入' },
    attention:      { text: colors.status.error,   bg: colors.status.errorBg,   defaultLabel: '需关注' },
    blocked:        { text: colors.brand.accent,   bg: colors.brand.accentLight, defaultLabel: '已阻塞' },
    done:           { text: colors.status.success, bg: colors.status.successBg, defaultLabel: '已完成' },
    failed:         { text: colors.status.error,   bg: colors.status.errorBg,   defaultLabel: '失败' },
    cancelled:      { text: colors.text.tertiary,  bg: colors.bg.muted,         defaultLabel: '已取消' },
    archived:       { text: colors.text.secondary, bg: colors.bg.muted,         defaultLabel: '已归档' },
    idle:           { text: colors.priority.p4,    bg: colors.priority.p4Bg,    defaultLabel: '空闲' },
  } as const;

  const entry = colorMap[status] ?? colorMap.idle;

  return (
    <View style={[styles.badge, { backgroundColor: entry.bg }]}>
      <Text style={[styles.text, { color: entry.text }]}>{label ?? entry.defaultLabel}</Text>
    </View>
  );
}

const styles = StyleSheet.create({
  badge: {
    paddingHorizontal: spacing.sm,
    paddingVertical: 2,
    borderRadius: radius.xs,
  },
  text: {
    fontSize: 11,
    fontWeight: '500',
  },
});
