package prompb

import "testing"

func benchmarkRequest() *WriteRequest {
	series := make([]TimeSeries, 0, 10)
	for i := 0; i < 10; i++ {
		series = append(series, TimeSeries{
			Labels: []Label{
				{Name: "__name__", Value: "harness_turns_total"},
				{Name: "model", Value: "claude-sonnet-5-5"},
			},
			Samples: []Sample{
				{Value: 1, Timestamp: 1700000000000},
				{Value: 2, Timestamp: 1700000001000},
			},
		})
	}
	return &WriteRequest{
		TimeSeries: series,
		Metadata: []MetricMetadata{
			{Type: MetricTypeCounter, MetricFamilyName: "harness_turns", Help: "Turns taken."},
		},
	}
}

func BenchmarkMarshal(b *testing.B) {
	request := benchmarkRequest()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = request.Marshal()
	}
}

func BenchmarkDecode(b *testing.B) {
	data := benchmarkRequest().Marshal()
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Decode(data); err != nil {
			b.Fatal(err)
		}
	}
}
