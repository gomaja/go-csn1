//go:build integration

package integration_test

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	rrc "github.com/gomaja/go-asn1/telecom/lte/rrc"
	"github.com/gomaja/go-csn1/ts36331/uecapability"
)

// TestLocalUuContainers reads local trace data only. No trace bytes or values
// derived from them belong in the repository.
func TestLocalUuContainers(t *testing.T) {
	path := os.Getenv("GO_CSN1_LTE_RRC_UU_JSON")
	if path == "" {
		t.Skip("GO_CSN1_LTE_RRC_UU_JSON is unset")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Errorf("close local trace: %v", err)
		}
	})
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 65536), 8<<20)
	var messages, cs, ps int
	for scanner.Scan() {
		var event struct {
			Name string `json:"event_name"`
			PDU  string `json:"pdu_hex"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			t.Fatal(err)
		}
		if event.Name != "UECapabilityInformation" {
			continue
		}
		messages++
		data, err := hex.DecodeString(event.PDU)
		if err != nil {
			t.Fatal(err)
		}
		var message rrc.ULDCCHMessage
		if err := message.UnmarshalUPER(data); err != nil {
			t.Fatalf("PDU %d: %v", messages, err)
		}
		if message.Message.C1 == nil || message.Message.C1.UeCapabilityInformation == nil {
			t.Fatalf("PDU %d: missing capability message", messages)
		}
		ce := message.Message.C1.UeCapabilityInformation.CriticalExtensions.C1
		if ce == nil || ce.UeCapabilityInformationR8 == nil {
			t.Fatalf("PDU %d: missing r8 IEs", messages)
		}
		for _, container := range ce.UeCapabilityInformationR8.UeCapabilityRATContainerList {
			switch container.RatType {
			case rrc.RATTypeGeranCs:
				cs++
				decoded, err := uecapability.DecodeGERANCS(container.UeCapabilityRATContainer)
				if err != nil {
					t.Fatalf("GERAN CS %d: %v", cs, err)
				}
				encoded, err := uecapability.EncodeGERANCS(decoded.Value)
				if err != nil || !bytes.Equal(encoded, container.UeCapabilityRATContainer) {
					t.Fatalf("GERAN CS %d: encode=%v", cs, err)
				}
			case rrc.RATTypeGeranPs:
				ps++
				decoded, err := uecapability.DecodeGERANPS(container.UeCapabilityRATContainer)
				if err != nil {
					t.Fatalf("GERAN PS %d: %v", ps, err)
				}
				encoded, err := uecapability.EncodeGERANPS(decoded.Value)
				if err != nil || !bytes.Equal(encoded, container.UeCapabilityRATContainer) {
					t.Fatalf("GERAN PS %d: encode=%v", ps, err)
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	t.Logf("UECapabilityInformation=%d GERAN-CS=%d GERAN-PS=%d", messages, cs, ps)
	if messages == 0 || cs == 0 || ps == 0 {
		t.Fatalf("missing expected GERAN containers")
	}
}

// TS 36.331 §6.3.6, UE-CapabilityRAT-ContainerList. Build the LTE envelope
// with the independent ASN.1 codec. The CS and PS octets are fixed input.
func capabilityPDU(t *testing.T, containers ...rrc.UECapabilityRATContainer) []byte {
	t.Helper()
	r8 := rrc.UECapabilityInformationR8IEs{UeCapabilityRATContainerList: containers}
	c1 := rrc.NewUECapabilityInformationCriticalExtensionsC1UeCapabilityInformationR8(r8)
	info := rrc.UECapabilityInformation{RrcTransactionIdentifier: 2, CriticalExtensions: rrc.NewUECapabilityInformationCriticalExtensionsC1(c1)}
	msg := rrc.ULDCCHMessage{Message: rrc.NewULDCCHMessageTypeC1(rrc.NewULDCCHMessageTypeC1UeCapabilityInformation(info))}
	data, err := msg.MarshalUPER()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func readContainers(t *testing.T, data []byte) []rrc.UECapabilityRATContainer {
	t.Helper()
	var msg rrc.ULDCCHMessage
	if err := msg.UnmarshalUPER(data); err != nil {
		t.Fatal(err)
	}
	if msg.Message.C1 == nil || msg.Message.C1.UeCapabilityInformation == nil {
		t.Fatal("missing capability information")
	}
	info := msg.Message.C1.UeCapabilityInformation
	ce := info.CriticalExtensions.C1
	if info.RrcTransactionIdentifier != 2 || ce == nil || ce.UeCapabilityInformationR8 == nil {
		t.Fatal("wrong transaction or critical extension")
	}
	return ce.UeCapabilityInformationR8.UeCapabilityRATContainerList
}

func TestSyntheticGERAN(t *testing.T) {
	cs := rrc.UECapabilityRATContainer{RatType: rrc.RATTypeGeranCs, UeCapabilityRATContainer: []byte{0x33, 3, 0x20, 0, 0, 0}}
	ps := rrc.UECapabilityRATContainer{RatType: rrc.RATTypeGeranPs, UeCapabilityRATContainer: []byte{0x10, 0}}
	for _, list := range [][]rrc.UECapabilityRATContainer{{cs}, {ps}, {ps, cs, ps}} {
		pdu := capabilityPDU(t, list...)
		for i := range pdu {
			var short rrc.ULDCCHMessage
			if short.UnmarshalUPER(pdu[:i]) == nil {
				t.Fatalf("accepted RRC prefix %d/%d", i, len(pdu))
			}
		}
		got := readContainers(t, pdu)
		if len(got) != len(list) {
			t.Fatalf("got %d containers", len(got))
		}
		for i, c := range got {
			b := c.UeCapabilityRATContainer
			if c.RatType != list[i].RatType || !bytes.Equal(b, list[i].UeCapabilityRATContainer) {
				t.Fatalf("container %d changed", i)
			}
			var encoded []byte
			var err error
			switch c.RatType {
			case rrc.RATTypeGeranCs:
				v, e := uecapability.DecodeGERANCS(b)
				if e != nil || v.Value.Classmark2.RevisionLevel != 1 || v.Value.Classmark2.RFPowerCapability != 0 {
					t.Fatalf("CS classmark: %v", e)
				}
				encoded, err = uecapability.EncodeGERANCS(v.Value)
			case rrc.RATTypeGeranPs:
				v, e := uecapability.DecodeGERANPS(b)
				entries := v.Value.Capability.MSRACapabilityValuePartStruct.Entries
				if e != nil || len(entries) != 1 {
					t.Fatalf("PS entries %d: %v", len(entries), e)
				}
				a := entries[0].AccessTechnologyTypeChoice.AccessCapabilities
				if a == nil || a.AccessTechnologyType != 1 || a.AccessCapabilities.Length != 0 {
					t.Fatal("wrong access technology or length")
				}
				encoded, err = uecapability.EncodeGERANPS(v.Value)
			}
			if err != nil || !bytes.Equal(encoded, b) {
				t.Fatalf("container %d replay: %v", i, err)
			}
		}
	}
	for _, bad := range []rrc.UECapabilityRATContainer{
		{RatType: rrc.RATTypeGeranCs, UeCapabilityRATContainer: []byte{0x32, 3, 0x20, 0, 0, 0}},
		{RatType: rrc.RATTypeGeranCs, UeCapabilityRATContainer: []byte{0x33, 3, 0x20}},
		{RatType: rrc.RATTypeGeranPs, UeCapabilityRATContainer: []byte{0xff}},
		{RatType: rrc.RATTypeGeranPs, UeCapabilityRATContainer: []byte{0xff, 0xff}},
	} {
		got := readContainers(t, capabilityPDU(t, cs, bad, ps))
		if len(got) != 3 {
			t.Fatal("missing malformed container")
		}
		var err error
		if bad.RatType == rrc.RATTypeGeranCs {
			_, err = uecapability.DecodeGERANCS(got[1].UeCapabilityRATContainer)
		} else {
			_, err = uecapability.DecodeGERANPS(got[1].UeCapabilityRATContainer)
		}
		if err == nil {
			t.Fatalf("accepted malformed container %x", bad.UeCapabilityRATContainer)
		}
	}
}
