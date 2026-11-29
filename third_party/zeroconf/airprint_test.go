package zeroconf

import (
	"testing"

	"github.com/miekg/dns"
)

func TestAirPrintSubtypeReply(t *testing.T) {
	service := NewServiceEntry("USB Printer", "_ipp._tcp,_universal", "local")
	service.Port = 8631
	service.HostName = "print-host.local."
	s := &Server{service: service, ttl: 120}
	query := new(dns.Msg).SetQuestion("_universal._sub._ipp._tcp.local.", dns.TypePTR)
	response := new(dns.Msg)
	if err := s.handleQuestion(query.Question[0], response, query, 0); err != nil {
		t.Fatal(err)
	}
	if len(response.Answer) != 1 {
		t.Fatalf("missing subtype PTR: %v", response.Answer)
	}
	ptr, ok := response.Answer[0].(*dns.PTR)
	if !ok || ptr.Hdr.Name != query.Question[0].Name || ptr.Ptr != service.ServiceInstanceName() {
		t.Fatalf("wrong PTR: %v", response.Answer[0])
	}
}
