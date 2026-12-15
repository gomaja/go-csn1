package registry

import (
	"github.com/gomaja/go-csn1/runtime"
	"github.com/gomaja/go-csn1/ts24008/classmark"
	"github.com/gomaja/go-csn1/ts24008/msnetcap"
	"github.com/gomaja/go-csn1/ts24008/msrac"
	"github.com/gomaja/go-csn1/ts36331/uecapability"
	"github.com/gomaja/go-csn1/ts44018/cellselection"
	"github.com/gomaja/go-csn1/ts44018/ecaccess"
	"github.com/gomaja/go-csn1/ts44018/ecimmediateassignment2"
	rries "github.com/gomaja/go-csn1/ts44018/ies"
	"github.com/gomaja/go-csn1/ts44018/measurement"
	"github.com/gomaja/go-csn1/ts44018/messages"
	"github.com/gomaja/go-csn1/ts44018/notification"
	"github.com/gomaja/go-csn1/ts44018/packetdlassignment"
	"github.com/gomaja/go-csn1/ts44018/packetdlassignment2"
	"github.com/gomaja/go-csn1/ts44018/restoctets"
	"github.com/gomaja/go-csn1/ts44018/vgcsreconfigure"
	"github.com/gomaja/go-csn1/ts44018/vgcsreconfigure2"
	"github.com/gomaja/go-csn1/ts44060/access"
	"github.com/gomaja/go-csn1/ts44060/ackmessages"
	"github.com/gomaja/go-csn1/ts44060/acknack"
	"github.com/gomaja/go-csn1/ts44060/assignmentmessages"
	"github.com/gomaja/go-csn1/ts44060/celldata"
	"github.com/gomaja/go-csn1/ts44060/containers"
	"github.com/gomaja/go-csn1/ts44060/controlmessages"
	"github.com/gomaja/go-csn1/ts44060/csgreport"
	"github.com/gomaja/go-csn1/ts44060/dbpschuplinkack"
	"github.com/gomaja/go-csn1/ts44060/dbpschuplinkack2"
	"github.com/gomaja/go-csn1/ts44060/dtmhandover"
	"github.com/gomaja/go-csn1/ts44060/dtmhandover2"
	"github.com/gomaja/go-csn1/ts44060/dtmhandover3"
	"github.com/gomaja/go-csn1/ts44060/ecmessages"
	"github.com/gomaja/go-csn1/ts44060/egprsmode2"
	"github.com/gomaja/go-csn1/ts44060/eutrancsgtarget"
	"github.com/gomaja/go-csn1/ts44060/ies"
	"github.com/gomaja/go-csn1/ts44060/mbmsassignment"
	"github.com/gomaja/go-csn1/ts44060/mbmsmessages"
	"github.com/gomaja/go-csn1/ts44060/measurementreport"
	ts44060messages "github.com/gomaja/go-csn1/ts44060/messages"
	"github.com/gomaja/go-csn1/ts44060/multipledownlink"
	"github.com/gomaja/go-csn1/ts44060/multipleuplinkassignment2"
	"github.com/gomaja/go-csn1/ts44060/neighbourcelldata"
	"github.com/gomaja/go-csn1/ts44060/nongprsoptions"
	"github.com/gomaja/go-csn1/ts44060/packetcsreleaseindication"
	"github.com/gomaja/go-csn1/ts44060/packetdownlinkassignment"
	"github.com/gomaja/go-csn1/ts44060/packetenhancedmeasurement"
	"github.com/gomaja/go-csn1/ts44060/packetmeasurementorder"
	"github.com/gomaja/go-csn1/ts44060/packetsysteminformationtype3"
	"github.com/gomaja/go-csn1/ts44060/packettimeslotreconfigure"
	"github.com/gomaja/go-csn1/ts44060/packetuplinkassignment"
	"github.com/gomaja/go-csn1/ts44060/padding"
	"github.com/gomaja/go-csn1/ts44060/pdchpairs"
	"github.com/gomaja/go-csn1/ts44060/pshandover"
	"github.com/gomaja/go-csn1/ts44060/pshandover2"
	"github.com/gomaja/go-csn1/ts44060/pshandoverradioresources3"
	"github.com/gomaja/go-csn1/ts44060/psi"
	"github.com/gomaja/go-csn1/ts44060/psilegacy"
	"github.com/gomaja/go-csn1/ts44060/psineighbours"
	"github.com/gomaja/go-csn1/ts44060/pulseformat"
	"github.com/gomaja/go-csn1/ts44060/radioaccesscapability"
	"github.com/gomaja/go-csn1/ts44060/servingcelldata"
	"github.com/gomaja/go-csn1/ts44060/singledownlink"
	"github.com/gomaja/go-csn1/ts44060/singleuplink"
	"github.com/gomaja/go-csn1/ts44060/utrancsgtarget"
)

func publishedDescriptors() []runtime.Descriptor {
	var out []runtime.Descriptor
	out = append(out, classmark.Descriptors()...)
	out = append(out, msrac.Descriptors()...)
	out = append(out, msnetcap.Descriptors()...)
	out = append(out, cellselection.Descriptors()...)
	out = append(out, measurement.Descriptors()...)
	out = append(out, restoctets.Descriptors()...)
	out = append(out, ies.Descriptors()...)
	out = append(out, rries.Descriptors()...)
	out = append(out, messages.Descriptors()...)
	out = append(out, ts44060messages.Descriptors()...)
	out = append(out, ecaccess.Descriptors()...)
	out = append(out, ecimmediateassignment2.Descriptors()...)
	out = append(out, notification.Descriptors()...)
	out = append(out, packetdlassignment.Descriptors()...)
	out = append(out, packetdlassignment2.Descriptors()...)
	out = append(out, vgcsreconfigure.Descriptors()...)
	out = append(out, vgcsreconfigure2.Descriptors()...)
	out = append(out, access.Descriptors()...)
	out = append(out, ackmessages.Descriptors()...)
	out = append(out, acknack.Descriptors()...)
	out = append(out, assignmentmessages.Descriptors()...)
	out = append(out, celldata.Descriptors()...)
	out = append(out, containers.Descriptors()...)
	out = append(out, controlmessages.Descriptors()...)
	out = append(out, csgreport.Descriptors()...)
	out = append(out, dbpschuplinkack.Descriptors()...)
	out = append(out, dbpschuplinkack2.Descriptors()...)
	out = append(out, dtmhandover.Descriptors()...)
	out = append(out, ecmessages.Descriptors()...)
	out = append(out, eutrancsgtarget.Descriptors()...)
	out = append(out, mbmsassignment.Descriptors()...)
	out = append(out, mbmsmessages.Descriptors()...)
	out = append(out, measurementreport.Descriptors()...)
	out = append(out, multipledownlink.Descriptors()...)
	out = append(out, neighbourcelldata.Descriptors()...)
	out = append(out, nongprsoptions.Descriptors()...)
	out = append(out, packetdownlinkassignment.Descriptors()...)
	out = append(out, packetenhancedmeasurement.Descriptors()...)
	out = append(out, packetmeasurementorder.Descriptors()...)
	out = append(out, packetsysteminformationtype3.Descriptors()...)
	out = append(out, packettimeslotreconfigure.Descriptors()...)
	out = append(out, packetuplinkassignment.Descriptors()...)
	out = append(out, padding.Descriptors()...)
	out = append(out, pdchpairs.Descriptors()...)
	out = append(out, pshandover.Descriptors()...)
	out = append(out, pshandoverradioresources3.Descriptors()...)
	out = append(out, psi.Descriptors()...)
	out = append(out, psilegacy.Descriptors()...)
	out = append(out, psineighbours.Descriptors()...)
	out = append(out, pulseformat.Descriptors()...)
	out = append(out, radioaccesscapability.Descriptors()...)
	out = append(out, servingcelldata.Descriptors()...)
	out = append(out, singledownlink.Descriptors()...)
	out = append(out, singleuplink.Descriptors()...)
	out = append(out, utrancsgtarget.Descriptors()...)
	out = append(out, uecapability.Descriptors()...)
	out = append(out, dtmhandover2.Descriptors()...)
	out = append(out, dtmhandover3.Descriptors()...)
	out = append(out, egprsmode2.Descriptors()...)
	out = append(out, multipleuplinkassignment2.Descriptors()...)
	out = append(out, packetcsreleaseindication.Descriptors()...)
	out = append(out, pshandover2.Descriptors()...)

	return out
}
