- Start Date: 2026-12-21
- Target Version: 1.x

# Summary

Allow a PipeCD project to issue an API key that can sync applications in that project. The first permission is `application.sync`. Existing read-only and read-write keys retain their permissions.

# Motivation

An automation job that calls `SyncApplication` currently needs a read-write key. That key can also call unrelated mutation methods such as `DeleteApplication`. A project should be able to give a job the permission needed to sync without giving it permission to delete applications.

# Detailed design

Add a distinct `SCOPED` API-key role and store an allowlist of permissions with scoped keys. Require at least one supported permission when creating a scoped key. Authorize a scoped key only when the RPC explicitly declares a permission and that permission is present on the key. Unknown permissions and RPCs without a permission mapping grant no access to scoped keys.

Map `SyncApplication` to `application.sync`. Keep the existing checks that the key is enabled and the application belongs to the authenticated project. A sync-only key cannot delete an application, even in the same project. This initial permission applies to all applications in the key's project.

The implementation should cover a same-project sync, a denied delete, a denied cross-project sync, a disabled scoped key, and existing read-only and read-write behavior. Test that a scoped key is rejected by the previous server version before enabling issuance in a mixed-version deployment. The existing API-key role switch rejects unknown values, which is the intended fail-closed behavior.

# Alternatives

Adding a permissions field to read-write keys would let an older server ignore the new field and authorize broader access. A separate role gives older servers a way to reject the new keys.

The WebService RPCs already use generated RBAC authorization. Extend that generator to the public API if maintainers prefer to make it the shared source of method permissions. The generator currently targets WebService, so reusing it would still require mapping public API methods and connecting API-key permissions to the authorizer.

# Unresolved questions

- Should the public API use the generated RBAC authorizer or its existing API-key authorization path?
- Should an automation client that polls a sync command receive a separate read permission for command status?
- What issuance guard, if any, should operators use while upgrading a mixed-version deployment?
