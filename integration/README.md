# Carrying-message integration tests

This separate module checks the local CSN.1 packages with the ASN.1 decoder of
their LTE carrying messages. Its go-asn1 dependency and Go 1.26.9 minimum apply
only to these tests; the main library module remains dependency-free.

Run the synthetic GERAN-CS and GERAN-PS cases from this directory. The last command also checks a local trace.

```sh
GOWORK=off go mod tidy -diff
GOWORK=off go test -tags=integration -count=1 ./...
GO_CSN1_LTE_RRC_UU_JSON=/path/to/local/uu.json GOWORK=off go test -tags=integration -count=1 -v ./...
```

`replace github.com/gomaja/go-csn1 => ..` tests the adjacent library checkout.
The synthetic cases always run with the integration tag. Only the optional trace
test skips when the variable is unset or empty. A configured path that cannot be
opened fails the test. Keep private trace bytes and decoded values out of this module.
