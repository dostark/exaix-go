# Pull request

## Summary

Describe the change and the phase step it implements.

## Gates

- [ ] `make check` passed locally.
- [ ] `make ci` passed in this pull request.
- [ ] The commit messages passed `tools/commitmsg`.

## Conformance and traceability

- [ ] Every changed behavior has a test that fails without the change.
- [ ] A conformance suite, fixture digest or reference revision is recorded where relevant.
- [ ] A port classification exists for every new ported area.
- [ ] The parent plan step names each completed criterion and its evidence.

## Safety

- [ ] No production package landed before its phase allows it.
- [ ] Layer and addon boundaries pass `make layercheck`.
- [ ] No new dependency without a recorded decision.
