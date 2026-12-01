# othrfund-go

The Othrfund API client for Go. Standard library only.

```sh
go get github.com/othrfund/othrfund-go
```

```go
c := othrfund.New("") // reads OTHRFUND_API_KEY
ref, err := c.Referrals.Create(ctx, &othrfund.ReferralCreateParams{
	ExternalID: "crm-1042",
	Company:    othrfund.ReferralCompany{Name: "Acme Ltd", Country: "GB"},
	Contact:    othrfund.ReferralContact{Name: "Jane Doe", Email: "jane@acme.example"},
})
```

Webhooks: `othrfund.VerifyWebhook(payload, r.Header, secret)` checks the Standard Webhooks signature and returns the event.

Documentation: https://developer.othrfund.com/docs

This repository is a mirror of the SDK in Othrfund's developer platform. Issues are welcome; changes are made upstream and published here.
