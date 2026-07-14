-- Migration 001 rollback: drop all tables, triggers, functions, and extensions
-- created by 000001_initial.up.sql.
--
-- WARNING: this migration is DESTRUCTIVE — all user profile data is permanently
-- lost. It is provided for development environment resets only and must never
-- be run against a production database.

-- ── RLS policies ──────────────────────────────────────────────────────────────
DROP POLICY IF EXISTS rls_violation_log_rls    ON rls_violation_log;
DROP POLICY IF EXISTS processed_events_rls     ON processed_events;
DROP POLICY IF EXISTS user_emails_rls          ON user_emails;
DROP POLICY IF EXISTS user_notification_preferences_rls ON user_notification_preferences;
DROP POLICY IF EXISTS user_llm_preferences_rls ON user_llm_preferences;
DROP POLICY IF EXISTS user_availability_rls    ON user_availability;
DROP POLICY IF EXISTS users_rls                ON users;

-- ── Triggers ──────────────────────────────────────────────────────────────────
DROP TRIGGER IF EXISTS user_emails_sync_primary          ON user_emails;
DROP TRIGGER IF EXISTS user_llm_preferences_touch_row    ON user_llm_preferences;
DROP TRIGGER IF EXISTS user_availability_touch_row       ON user_availability;
DROP TRIGGER IF EXISTS users_touch_row                   ON users;

-- ── Tables (child tables before parent) ──────────────────────────────────────
DROP TABLE IF EXISTS rls_violation_log                 CASCADE;
DROP TABLE IF EXISTS processed_events                  CASCADE;
DROP TABLE IF EXISTS user_emails                       CASCADE;
DROP TABLE IF EXISTS user_notification_preferences     CASCADE;
DROP TABLE IF EXISTS user_llm_preferences              CASCADE;
DROP TABLE IF EXISTS user_availability                 CASCADE;
DROP TABLE IF EXISTS users                             CASCADE;

-- ── Functions ─────────────────────────────────────────────────────────────────
DROP FUNCTION IF EXISTS sync_primary_email();
DROP FUNCTION IF EXISTS touch_row();
DROP FUNCTION IF EXISTS app_tenant_id();

-- ── Extensions ────────────────────────────────────────────────────────────────
DROP EXTENSION IF EXISTS pgcrypto;
