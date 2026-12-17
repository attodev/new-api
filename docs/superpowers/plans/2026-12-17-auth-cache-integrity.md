# 인증 캐시 무결성 검증 Implementation Plan

> **For agentic workers:** Use superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax.

**Goal:** upstream `706144769`를 O12 상주 잔액 캐시와 맞춰 develop에 반영한다.

**Architecture:** upstream 커밋을 cherry-pick하고, `writeUserCache`가 서명한 뒤 상주 스크립트로 갈라지게 한다. `FreshUntil`은 `CacheExpiresAt`으로 합친다.

**Tech Stack:** Go, go-redis Lua, GORM, miniredis, testify.

**Spec:** `docs/superpowers/specs/2026-12-17-auth-cache-integrity-design.md`

## Global Constraints

- `userCacheSchemaVersion`은 2 그대로. DB 스키마 변경 없음.
- 서명이 틀려도 정수인 `Quota`와 해시 TTL은 바꾸지 않는다.
- upstream 파일의 포크 변경은 `// fork: O12` 훅으로만 둔다. 포크 테스트는 `*_fork_test.go`.

## Review Focus

- 정상 해시를 읽을 때마다 DB를 읽는 회귀(화면에는 드러나지 않음) → DB 조회 0회를 확인.
- 업그레이드 직후 첫 요청에서 배치 대기분이 사라짐 → 서명 없는 해시의 잔액 유지.
- `CRYPTO_SECRET`이 다른 서버가 섞임 → 잔액 유지.
- 깨진 `Quota` 때문에 계속 거절됨 → 복구 뒤 차감 성공.
- 상주를 끈 환경 → upstream과 같은 TTL과 필드.

### Task 1: 상주 캐시의 서명과 검증

**Files:** Create `model/auth_cache_integrity_fork_test.go`; cherry-pick `706144769`; Modify `model/user_cache.go`, `model/user_auth_cache.go`, `model/user_cache_fresh_fork.go`, `model/user_cache_fresh_fork_test.go`, `model/user_cache_fresh_fence_fork_test.go`, `model/user_quota_drift_fork_test.go`.

**Interfaces:** Produces `writeUserCacheResident(user *UserBase, mac, includeQuotaArg string) (int, error)`; removes `UserBase.FreshUntil`, `userInfoFreshUntil`, `userInfoStale`, `errUserInfoStale`.

- [ ] 역할 조작 테스트를 쓰고 지금 코드에서 실패하는지 확인한다.
- [ ] cherry-pick하고 `UserBase` 충돌을 upstream 쪽으로 푼다.
- [ ] 상주 스크립트: `CacheExpiresAt`·`CacheMAC`을 쓰고, 정수가 아닌 `Quota`를 바꾼 경우 2를 돌려준다. 2면 `requeueUserCacheRepair`.
- [ ] 설계 §8의 나머지 포크 테스트를 더하고 `go test ./model ./middleware ./service ./controller`를 통과시킨다.
- [ ] 되돌려 보기: 서명 분기를 upstream 순서로 되돌리면 "DB 조회 0회" 테스트가 실패하는지 확인한다.
- [ ] 커밋.

### Task 2: 전체 확인과 문서

**Files:** Modify `docs/fork-overlays.md`, `docs/manuals/*.md`, `docs/2026-10-15-quota-cache-residency.md`.

- [ ] build, vet, 전체 `go test ./...`.
- [ ] 실제 PostgreSQL·Redis에서 업그레이드, 조작, 배치 차감을 확인한다.
- [ ] `FreshUntil`을 설명하는 운영 문서와 overlay 목록을 고치고 커밋한다.
