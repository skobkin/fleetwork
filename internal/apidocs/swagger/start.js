'use strict';

SwaggerUIBundle({
  url: '/api/v1/openapi.yaml',
  dom_id: '#swagger-ui',
  // No requests to other sites, and nothing that changes data from this page.
  validatorUrl: null,
  queryConfigEnabled: false,
  supportedSubmitMethods: ['get'],
});
